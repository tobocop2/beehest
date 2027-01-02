package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/tobocop2/beehest/internal/model"
)

// ItemStore is the item list of one project with the local tracker. Close ends its use of the file.
type ItemStore interface {
	Add(ctx context.Context, id, title, body string) error
	Edit(ctx context.Context, id string, title, body *string) error
	Item(ctx context.Context, id string) (map[string]string, error)
	ItemList(ctx context.Context, label string) ([]model.Item, error)
	Close() error
}

// ItemOpener opens the item list of a project. A nil value leaves the item commands out and the run check off.
type ItemOpener func(ctx context.Context, project model.Project) (ItemStore, error)

const (
	titleFlag    = "title"
	bodyFileFlag = "body-file"
)

// addItems adds the item command when the build has an item list.
func (f flowCommands) addItems(root *cobra.Command) {
	if len(f.items) == 0 {
		return
	}

	item := &cobra.Command{Use: "item", Short: "Add, change and list the items of a project that has the local tracker"}
	item.AddCommand(f.itemAddCommand(), f.itemEditCommand(), f.itemListCommand())
	root.AddCommand(item)
}

// itemText is what the flags of item add and item edit give.
type itemText struct {
	title, bodyFile string
}

// addTextFlags adds the flags that give the title and the body of an item. note ends the help of each flag.
func addTextFlags(command *cobra.Command, text *itemText, note string) {
	command.Flags().StringVar(&text.title, titleFlag, "", "the title of the item "+note)
	command.Flags().StringVar(&text.bodyFile, bodyFileFlag, "", "the file that holds the body of the item "+note)
}

func (f flowCommands) itemAddCommand() *cobra.Command {
	var flag string

	var text itemText

	command := &cobra.Command{
		Use:   "add <project> <id> --title <title> --body-file <file>",
		Short: "Add an open item to a project that has the local tracker",
		Long:  "Add an open item to a project that has the local tracker. The item id is a name such as fix-login. The body is the text of the file: the agent reads it as the task.",
		Args:  cobra.ExactArgs(projectAndItem),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.itemAdd(cmd, flag, itemChange{project: args[0], id: args[1], itemText: text})
		},
	}
	addConfigFlag(command, &flag)
	addTextFlags(command, &text, "(required)")

	return command
}

func (f flowCommands) itemEditCommand() *cobra.Command {
	var flag string

	var text itemText

	command := &cobra.Command{
		Use:   "edit <project> <id> [--title <title>] [--body-file <file>]",
		Short: "Change the title or the body of an item of a project that has the local tracker",
		Long:  "Change the title, the body or both of an item that is not closed, in a project that has the local tracker. A flag that you leave out keeps its value. The next run of the item reads the new text. A run that is open or failed keeps the text that it read, also after beehest resume.",
		Args:  cobra.ExactArgs(projectAndItem),
		RunE: func(cmd *cobra.Command, args []string) error {
			return f.itemEdit(cmd, flag, itemChange{project: args[0], id: args[1], itemText: text})
		},
	}
	addConfigFlag(command, &flag)
	addTextFlags(command, &text, "(default: keep it)")

	return command
}

// projectAndItem is the count of the arguments: the project and the item id.
const projectAndItem = 2

// itemChange is what the user gives to add or to edit an item.
type itemChange struct {
	project, id string
	itemText
}

// read checks the id and each flag that given names, and returns the title and the text of the body file. A flag that given does not name gives nil.
func (n itemChange) read(given func(flag string) bool) (title, body *string, err error) {
	if err := n.check(given); err != nil {
		return nil, nil, err
	}

	if given(titleFlag) {
		title = &n.title
	}

	if given(bodyFileFlag) {
		body, err = n.bodyText()
	}

	return title, body, err
}

// edited reads the flags of item edit. It refuses an edit that names none.
func (n itemChange) edited(given func(flag string) bool) (title, body *string, err error) {
	if !given(titleFlag) && !given(bodyFileFlag) {
		return nil, nil, fmt.Errorf("give what to change with --%s, --%s or both", titleFlag, bodyFileFlag)
	}

	return n.read(given)
}

// check refuses a flag with no value and a bad item id.
func (n itemChange) check(given func(flag string) bool) error {
	switch {
	case given(titleFlag) && n.title == "":
		return fmt.Errorf("give the title of the item with --%s", titleFlag)
	case given(bodyFileFlag) && n.bodyFile == "":
		return fmt.Errorf("give the file that holds the body of the item with --%s", bodyFileFlag)
	}

	return itemID(n.id)
}

func (n itemChange) bodyText() (*string, error) {
	text, err := os.ReadFile(filepath.Clean(n.bodyFile))
	if err != nil {
		return nil, fmt.Errorf("read the body file: %w. Name a file that exists with --%s", err, bodyFileFlag)
	}

	content := string(text)

	return &content, nil
}

// everyFlag is the choice of item add, which needs each flag.
func everyFlag(string) bool { return true }

func (f flowCommands) itemAdd(cmd *cobra.Command, flag string, item itemChange) error {
	title, body, err := item.read(everyFlag)
	if err != nil {
		return err
	}

	project, err := f.localProject(cmd, flag, item.project)
	if err != nil {
		return err
	}

	err = f.withItems(project, func(items ItemStore) error { return items.Add(f.ctx, item.id, *title, *body) })
	if err != nil {
		return err
	}

	// A failed write to stdout has no recovery.
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "added item %s to project %s\n", item.id, item.project)

	return nil
}

func (f flowCommands) itemEdit(cmd *cobra.Command, flag string, item itemChange) error {
	title, body, err := item.edited(cmd.Flags().Changed)
	if err != nil {
		return err
	}

	project, err := f.localProject(cmd, flag, item.project)
	if err != nil {
		return err
	}

	err = f.withItems(project, func(items ItemStore) error { return items.Edit(f.ctx, item.id, title, body) })
	if err != nil {
		return err
	}

	item.printEdited(cmd.OutOrStdout())

	return nil
}

// printEdited says that the item changed and which runs keep the old text.
func (n itemChange) printEdited(out io.Writer) {
	// A failed write to stdout has no recovery.
	_, _ = fmt.Fprintf(out, "changed item %s of project %s\n"+
		"The next run of the item reads the new text. A run that is open or failed keeps the text that it read, also after beehest resume. "+
		"To give such a run the new text, run beehest cancel %s, then beehest run %s %s.\n", n.id, n.project, n.id, n.id, n.project)
}

func (f flowCommands) itemListCommand() *cobra.Command {
	var flag string

	command := &cobra.Command{
		Use:   "list <project>",
		Short: "List the open items of a project that has the local tracker",
		Args:  cobra.ExactArgs(1),
		RunE:  func(cmd *cobra.Command, args []string) error { return f.itemList(cmd, flag, args[0]) },
	}
	addConfigFlag(command, &flag)

	return command
}

func (f flowCommands) itemList(cmd *cobra.Command, flag, name string) error {
	project, err := f.localProject(cmd, flag, name)
	if err != nil {
		return err
	}

	items, err := f.openItems(project)
	if err != nil {
		return err
	}

	printItems(cmd.OutOrStdout(), name, items)

	return nil
}

// openItems reads the open items of the project.
func (f flowCommands) openItems(project model.Project) ([]model.Item, error) {
	var items []model.Item

	err := f.withItems(project, func(store ItemStore) error {
		var err error

		items, err = store.ItemList(f.ctx, "")

		return err
	})

	return items, err
}

// printItems writes one line for each item: the id, a tab, the title.
func printItems(stdout io.Writer, project string, items []model.Item) {
	// A failed write to stdout has no recovery.
	if len(items) == 0 {
		_, _ = fmt.Fprintf(stdout, "no items in project %s\n", project)

		return
	}

	for _, item := range items {
		_, _ = fmt.Fprintf(stdout, "%s\t%s\n", item.ID, item.Title)
	}
}

// localProject loads the config and returns the named project. It refuses a project whose tracker is not local.
func (f flowCommands) localProject(cmd *cobra.Command, flag, name string) (model.Project, error) {
	cfg, _, err := f.options(cmd.ErrOrStderr(), flag)
	if err != nil {
		return model.Project{}, err
	}

	if _, err = chooseProject(cfg, []string{name}); err != nil {
		return model.Project{}, err
	}

	project := cfg.Projects[name].Project
	if f.items[project.Tracker] == nil {
		return model.Project{}, fmt.Errorf("project %s has the %s tracker. beehest item works only on a project with a tracker that holds a local list. Add and change the items of this project in the %s tracker", name, project.Tracker, project.Tracker)
	}

	return project, nil
}

// withItems opens the item list of the project, runs fn and closes the list. The caller has checked that the tracker of the project has an opener.
func (f flowCommands) withItems(project model.Project, fn func(ItemStore) error) error {
	items, err := f.items[project.Tracker](f.ctx, project)
	if err != nil {
		return err
	}

	return errors.Join(fn(items), items.Close())
}

// knownItem refuses an item that a project with a local item list does not have. Another tracker has no list here, so it passes.
// The run refuses before the engine opens, so a typo in an id takes no claim and starts nothing.
func (f flowCommands) knownItem(project model.Project, item string) error {
	if f.items[project.Tracker] == nil {
		return nil
	}

	return f.withItems(project, func(items ItemStore) error {
		_, err := items.Item(f.ctx, item)

		return err
	})
}
