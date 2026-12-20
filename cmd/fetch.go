package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/mamezou-tech/sbgraph/pkg/file"

	"github.com/mamezou-tech/sbgraph/pkg/api"
	"github.com/mamezou-tech/sbgraph/pkg/types"
	"github.com/spf13/cobra"
)

const timeLayout = "2006-01-02 15:04"

var fetchCmd = &cobra.Command{
	Use:   "fetch",
	Short: "Fetch all pages of the project",
	Long: LongUsage(`
		Fetch all page data of the project.

		  sbgraph fetch

		Page list data will be saved as JSON file at '<WorkDir>/<project name>.json'.
		Each Page data will be saved as JSON file in '<WorkDir>/<project name>'.
		The file name consists of the page ID.
	`),
	Run: func(cmd *cobra.Command, args []string) {
		doFetch(cmd)
	},
}

func init() {
	fetchCmd.PersistentFlags().BoolP(
		"latest", "l", false,
		"Fetch latest list. Individual pages are not retrieved.")
	rootCmd.AddCommand(fetchCmd)
}

func doFetch(cmd *cobra.Command) {
	latest, _ := cmd.PersistentFlags().GetBool("latest")
	projectName := config.CurrentProject
	CheckProject(projectName)
	projectUsers, err := fetchProjectUsers(projectName)
	CheckErr(err)
	if latest {
		fetchLatestList(api.Limit, projectName, projectUsers)
	} else {
		project, err := fetchIndex(projectName)
		CheckErr(err)
		fmt.Printf("fetch all pages, %s : %d\n", project.Name, project.Count)
		err = fetchPageList(project, projectUsers)
		CheckErr(err)
		groups, err := dividePagesList(3, projectName)
		CheckErr(err)
		path := fmt.Sprintf("%s/%s", config.WorkDir, projectName)
		file.CreateDir(path)
		start := time.Now()
		err = fetchPagesInParallel(projectName, groups, projectUsers)
		elapsed := time.Since(start)
		fmt.Printf("took %s\n", elapsed)
		CheckErr(err)
	}
}

func fetchLatestList(num int, projectName string, projectUsers map[string]types.User) {
	fmt.Printf("fetch top %d of %s\n", num, projectName)
	path := fmt.Sprintf("%s/%s", config.WorkDir, projectName)
	file.CreateDir(path)
	var proj types.Project
	proj.Name = projectName
	proj.Count = num
	err := fetchPageList(proj, projectUsers)
	CheckErr(err)
}

func fetchProjectUsers(projectName string) (map[string]types.User, error) {
	data, err := api.FetchProjectUsers(projectName)
	if err != nil {
		return nil, err
	}
	var projectUsers types.ProjectUsers
	if err := json.Unmarshal(data, &projectUsers); err != nil {
		return nil, err
	}
	users := map[string]types.User{}
	for _, user := range projectUsers.Users {
		if user.DisplayName == "" {
			user.DisplayName = user.Name
		}
		users[user.ID] = user
	}
	return users, nil
}

func fetchIndex(projectName string) (types.Project, error) {
	data, err := api.FetchIndex(projectName)
	var project types.Project
	if err != nil {
		return project, err
	}
	err = json.Unmarshal(data, &project)
	if err != nil {
		return project, err
	}
	return project, nil
}

func fetchPageList(project types.Project, projectUsers map[string]types.User) error {
	pages := []types.Page{}
	for skip := 0; skip < project.Count; skip += api.Limit {
		data, err := api.FetchPageList(project.Name, skip)
		if err != nil {
			return err
		}
		var proj types.Project
		err = json.Unmarshal(data, &proj)
		if err != nil {
			return err
		}
		for _, page := range proj.Pages {
			enrichPageUsers(&page, projectUsers)
			pages = append(pages, page)
		}
	}
	contrib, err := readContrib()
	if err != nil {
		return err
	}
	for idx, page := range pages {
		u, contains := contrib[page.Author.ID]
		if contains {
			pages[idx].Author.Name = u.UserName
			pages[idx].Author.DisplayName = u.UserName
		}
	}
	project.Pages = pages
	jst, _ := time.LoadLocation("Asia/Tokyo")
	project.Date = time.Now().In(jst).Format(timeLayout)
	data, _ := json.Marshal(project)
	if err := file.WriteBytes(data, project.Name+".json", config.WorkDir); err != nil {
		return err
	}
	return nil
}

func enrichPageUsers(page *types.Page, projectUsers map[string]types.User) {
	if user, ok := projectUsers[page.Author.ID]; ok {
		page.Author.Name = user.Name
		page.Author.DisplayName = user.DisplayName
	}
	for idx, collaborator := range page.Collaborators {
		if user, ok := projectUsers[collaborator.ID]; ok {
			page.Collaborators[idx].Name = user.Name
			page.Collaborators[idx].DisplayName = user.DisplayName
		}
	}
}

func readContrib() (map[string]types.Contribution, error) {
	contrib := map[string]types.Contribution{}
	bytes, err := file.ReadBytes(config.CurrentProject+"_contrib.json", config.WorkDir)
	if os.IsNotExist(err) {
		return contrib, nil
	}
	if err != nil {
		return contrib, err
	}
	err = json.Unmarshal(bytes, &contrib)
	return contrib, err
}

func dividePagesList(multiplicity int, projectName string) ([][]types.Page, error) {
	var divided [][]types.Page
	var proj types.Project
	err := proj.ReadFrom(projectName, config.WorkDir)
	if err != nil {
		return divided, err
	}
	fmt.Printf("Total pages : %d\n", len(proj.Pages))
	chunkSize := len(proj.Pages) / multiplicity
	fmt.Printf("Chunk size : %d\n", chunkSize)
	for i := 0; i < len(proj.Pages); i += chunkSize {
		end := i + chunkSize
		if end > len(proj.Pages) {
			end = len(proj.Pages)
		}
		divided = append(divided, proj.Pages[i:end])
	}
	totalCount := 0
	for _, pages := range divided {
		totalCount += len(pages)
		fmt.Printf("Size of chunk %d\n", len(pages))
	}
	fmt.Printf("Total pages to be fetched %d\n", totalCount)
	return divided, nil
}

func fetchPagesInParallel(projectName string, groups [][]types.Page, projectUsers map[string]types.User) error {
	var wg sync.WaitGroup
	errs := make([]error, len(groups))
	for i, pages := range groups {
		wg.Go(func() {
			errs[i] = fetchPagesByGroup(projectName, pages, projectUsers)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func fetchPagesByGroup(projectName string, pages []types.Page, projectUsers map[string]types.User) error {
	for _, page := range pages {
		fmt.Println(page.Title)
		if err := fetchPage(projectName, page.Title, page.ID, projectUsers); err != nil {
			return fmt.Errorf("failed to fetch page %q (%s): %w", page.Title, page.ID, err)
		}
	}
	return nil
}

func fetchPage(projectName string, title string, index string, projectUsers map[string]types.User) error {
	data, err := api.FetchPage(projectName, title)
	if err != nil {
		return err
	}
	var page types.Page
	if err := json.Unmarshal(data, &page); err != nil {
		return err
	}
	enrichPageUsers(&page, projectUsers)
	data, err = json.Marshal(page)
	if err != nil {
		return err
	}
	fileName := fmt.Sprintf("%s.json", index)
	path := fmt.Sprintf("%s/%s", config.WorkDir, projectName)
	if err := file.WriteBytes(data, fileName, path); err != nil {
		return err
	}
	return nil
}
