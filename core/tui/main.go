package tui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"github.com/opensvc/om3/v3/core/client"
	"github.com/opensvc/om3/v3/core/clientcontext"
	"github.com/opensvc/om3/v3/core/clusterdump"
	"github.com/opensvc/om3/v3/core/commoncmd"
	"github.com/opensvc/om3/v3/core/console"
	"github.com/opensvc/om3/v3/core/event"
	"github.com/opensvc/om3/v3/core/monitor"
	"github.com/opensvc/om3/v3/core/naming"
	"github.com/opensvc/om3/v3/core/oxcmd"
	"github.com/opensvc/om3/v3/core/pool"
	"github.com/opensvc/om3/v3/daemon/api"
	"github.com/opensvc/om3/v3/daemon/msgbus"
	"github.com/opensvc/om3/v3/util/hostname"
	"github.com/opensvc/om3/v3/util/logreader"
)

type (
	Position struct {
		row int
		col int
	}

	PoolData struct {
		pool.Status
		Node string
	}

	AskInputData struct {
		label       string
		defaultText string
	}

	// errsMessage is a message queued for display in the errors bar.
	errsMessage struct {
		color tcell.Color
		text  string
	}

	CreateTableOptions struct {
		title             string
		titles            []string
		elementsList      [][]string
		selectableColumns []int
		capture           func(event *tcell.EventKey, v *tview.Table) *tcell.EventKey
	}

	HbStatusFilter struct {
		Name     string
		NodeName string
	}

	HeaderCell struct {
		Title           string
		Value           string
		TitleSelectable bool
		ValueSelectable bool
	}

	HeaderObject struct {
		Left     HeaderCell
		Right    HeaderCell
		Populate func(row int)
	}

	App struct {
		*monitor.Frame

		user       string
		eventCount uint64

		stack viewStack

		// focusedView mirrors the id of the focused stack frame, for the
		// goroutines running off the tview loop.
		focusedView atomic.Int32

		app      *tview.Application
		top      *tview.TextView
		head     *tview.Table
		errs     *tview.TextView
		textView *tview.TextView
		help     *tview.TextView
		keys     *tview.Table
		objects  *tview.Table
		flex     *tview.Flex
		command  *tview.InputField
		contexts *tview.List
		options  *Options

		client       *client.T
		streamClient *client.T

		lastDraw time.Time

		// selectedElement is the element the focused view drilled down
		// into. Saved in and restored from the navigation stack frames.
		selectedElement string

		// mounted is the layout of the focused view.
		mounted mountSpec

		events        chan event.Event
		stopEvents    atomic.Bool
		eventsCancel  context.CancelFunc
		isInEventView atomic.Bool

		isOnConfirmation bool

		viewPath naming.Path
		viewNode string

		// viewNodeIssues is the node whose configuration issues the
		// issues view lists.
		viewNodeIssues string
		viewKey        string
		viewRID        string

		focused bool

		hbFilter HbStatusFilter

		lastUpdatedAt time.Time

		firstInstanceCol int
		firstObjectRow   int

		headerRightCol int

		maxRetries      int
		displayInterval time.Duration

		selectedNodes     map[string]any
		selectedPaths     map[string]any
		selectedInstances map[[2]string]any
		selectedRIDs      map[[3]string]any

		// errsC carries the messages printf() queues for the errors bar, and
		// errsLinger is how long each of them stays displayed.
		errsC      chan errsMessage
		errsLinger time.Duration
		errC       chan error
		restartC   chan error
		stopC      chan struct{}
		stopOnce   sync.Once
		exitFlag   atomic.Bool

		logCloser AtomicCloserSlice
	}

	getter interface {
		Get() ([]byte, error)
	}
)

var (
	colorNone      = tcell.ColorNone
	colorSelected  = tcell.ColorDarkSlateGray
	colorTitle     = tcell.ColorGray
	colorHead      = tcell.NewHexColor(0x315B7E)
	colorHead2     = tcell.NewHexColor(0x386890)
	colorHead3     = tcell.NewHexColor(0x23415A)
	colorHighlight = tcell.ColorWhite

	dataLostMessage            = "I understand data will be lost."
	confLostMessage            = "I understand the configuration will be lost."
	serviceInterruptionMessage = "I understand the selected services may be temporarily interrupted during failover, or durably interrupted if no failover is configured."

	// stateOnlyUnprovisionMessage is what a state only unprovision is
	// confirmed with: it destroys nothing and stops nothing.
	stateOnlyUnprovisionMessage = "I understand the selected resources will be marked unprovisioned, and not started on the node until provisioned again."
)

type Options struct {
	Selector string
}

func Run(options *Options) error {
	app := NewApp(options)
	os.Setenv("COLORTERM", "truecolor")
	if options != nil {
		if options.Selector != "" {
			app.Frame.Selector = options.Selector
		}
	}
	return app.Run()
}

func (t *App) updateHead() {
	conn := func() string {
		endpoint := ""
		if t.client != nil {
			endpoint = t.client.Hostname()
		}
		switch {
		case t.user == "" && endpoint == "":
			return ""
		case t.user != "" && endpoint == "":
			return fmt.Sprintf("%s@%s (uds)", t.user, hostname.Hostname())
		default:
			return fmt.Sprintf("%s@%s", t.user, endpoint)
		}
	}
	var title string
	if box, ok := t.body().(interface{ GetTitle() string }); ok {
		title = box.GetTitle()
	}

	t.head.SetCell(0, 0, tview.NewTableCell(conn()).SetBackgroundColor(colorHead3))
	t.head.SetCell(0, 1, tview.NewTableCell(" "+t.Frame.Current.Cluster.Config.Name).SetBackgroundColor(colorHead))
	t.head.SetCell(0, 2, tview.NewTableCell(" "+title).SetBackgroundColor(colorHead2).SetExpansion(1))
}

func NewApp(options *Options) *App {
	return &App{
		stack:            viewStack{{id: viewObject}},
		firstInstanceCol: 5,
		headerRightCol:   3,
		maxRetries:       600,
		displayInterval:  500 * time.Millisecond,
		Frame: &monitor.Frame{
			Selector: "*/svc/*",
			Sections: []string{},
		},
		options:           options,
		selectedNodes:     make(map[string]any),
		selectedPaths:     make(map[string]any),
		selectedInstances: make(map[[2]string]any),
		selectedRIDs:      make(map[[3]string]any),
		errC:              make(chan error),
		restartC:          make(chan error),
		stopC:             make(chan struct{}),
		errsC:             make(chan errsMessage, 8),
		errsLinger:        5 * time.Second,
		events:            make(chan event.Event, 100),
	}
}

// resetSelected drops the selection of the focused view and returns the number
// of entries it dropped.
func (t *App) resetSelected() int {
	switch t.focus() {
	case viewInstance:
		n := len(t.selectedRIDs)
		t.resetSelectedRIDs()
		return n
	default:
		return 0
	}
}

func (t *App) resetAllSelected() {
	t.resetSelectedNodes()
	t.resetSelectedPaths()
	t.resetSelectedInstances()
	t.resetSelectedRIDs()
}

func (t *App) initHeadTextView() {
	t.head = tview.NewTable()
	t.head.SetBorder(false)
}

func (t *App) initErrsTextView() {
	t.errs = tview.NewTextView()
	t.errs.SetBorder(false)
}

func (t *App) initApp() {
	t.initHeadTextView()
	t.initObjectsTable()
	t.initErrsTextView()

	t.app = tview.NewApplication()
	t.flex = tview.NewFlex().SetDirection(tview.FlexRow)
	t.app.SetRoot(t.flex, true)
	t.mount(t.objects)

	go t.runErrsBar()

	t.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if t.command != nil {
			return event
		}
		if t.focused {
			return event
		}
		switch event.Key() {
		case tcell.KeyESC:
			if n := t.resetSelected(); n > 0 || (t.atRoot() && t.Frame.Selector == t.defaultSelector()) {
				return event
			}
			t.back()
		}
		switch event.Rune() {
		case ':':
			t.onRuneColumn(event)
			return nil
		case '/':
			t.onRuneSlash(event)
			return nil
		case 'c':
			t.onRuneC(event)
		case 'e':
			if t.viewPath.Kind == naming.KindCfg || t.viewPath.Kind == naming.KindSec {
				return event
			}
			t.onRuneE(event)
		case 'h':
			t.onRuneH(event)
		case 'l':
			t.nav(viewLog)
		case 'q':
			t.stop()
		case 'r':
			t.onRuneR(event)
		case 't':
			if t.focus() == viewInstance && strings.HasPrefix(t.viewRID, "container") {
				t.onRuneT(event)
			}
		}
		return event
	})
}

func (t *App) init() error {
	t.initApp()

	monitor.InitColor()

	return nil
}

// updateContextList is the viewContext enter hook: it builds the context table
// and mounts it.
func (t *App) updateContextList() {
	cfg, err := clientcontext.Load()
	if err != nil {
		t.errorf("%s", err)
	}

	v := tview.NewTable()
	v.SetSelectable(true, false)
	v.SetTitle("connect to")

	v.SetCell(0, 0, tview.NewTableCell("CONTEXT").SetTextColor(colorTitle).SetSelectable(false))
	v.SetCell(0, 1, tview.NewTableCell("ENDPOINT").SetTextColor(colorTitle).SetSelectable(false))
	v.SetCell(0, 2, tview.NewTableCell("USER").SetTextColor(colorTitle).SetSelectable(false))
	v.SetCell(0, 3, tview.NewTableCell("NAMESPACE").SetTextColor(colorTitle).SetSelectable(false))

	row := 1
	v.SetCell(row, 0, tview.NewTableCell("").SetSelectable(true))
	v.SetCell(row, 1, tview.NewTableCell("localhost").SetSelectable(false))
	v.SetCell(row, 2, tview.NewTableCell("root").SetSelectable(false))
	v.SetCell(row, 3, tview.NewTableCell(os.Getenv("OSVC_NAMESPACE")).SetSelectable(false))

	contexts := make([]string, len(cfg.Contexts))
	i := 0
	for context := range cfg.Contexts {
		contexts[i] = context
		i++
	}
	sort.Strings(contexts)
	for _, name := range contexts {
		data := cfg.Contexts[name]
		row++
		selectable := true
		cluster, clusterOk := cfg.Clusters[data.ClusterRefName]
		if clusterOk {
			v.SetCell(row, 1, tview.NewTableCell(cluster.Server).SetSelectable(false))
		} else {
			v.SetCell(row, 1, tview.NewTableCell("-").SetSelectable(false))
		}
		user := data.UserRefName
		if user == "" {
			// No user: the openid issuer of the cluster says who.
			user = "-"
		}
		v.SetCell(row, 2, tview.NewTableCell(user).SetSelectable(false))
		selectable = cfg.Selectable(data)
		v.SetCell(row, 0, tview.NewTableCell(name).SetSelectable(selectable))
		var namespace string
		if data.Namespace != nil {
			namespace = *data.Namespace
		}
		v.SetCell(row, 3, tview.NewTableCell(namespace).SetSelectable(false))
	}

	v.SetSelectedFunc(func(row, col int) {
		c := v.GetCell(row, col).Text
		os.Setenv("OSVC_CONTEXT", c)
		if cli, err := client.New(); err != nil {
			t.errorf("%s", err)
		} else if resp, err := cli.GetAuthWhoAmIWithResponse(context.Background()); err != nil {
			t.errorf("%s", err)
			t.navRoot(viewContext)
		} else if resp.StatusCode() == http.StatusOK {
			t.client = cli
			if streamClient, err := client.New(client.WithTimeout(0)); err != nil {
				t.errorf("new stream client: %s", err)
				t.navRoot(viewContext)
			} else {
				t.streamClient = streamClient
				t.user = resp.JSON200.Name
				t.reconnect()
				if resp.JSON200.RawGrant == "heartbeat" {
					// this user is only granted the relay view: keep the
					// context view as the stack root, so ESC comes back here.
					t.resetStack(viewContext)
					t.nav(viewRelay)
				} else {
					t.navRoot(viewObject)
				}
			}
		}
	})

	t.mount(v)
}

func (t *App) Run() error {
	if err := t.init(); err != nil {
		return err
	}
	go t.runEventReader()
	t.initContext()
	return explainTermError(t.app.Run())
}

func (t *App) initContext() {
	if cli, err := client.New(); err != nil {
		t.errorf("%s", err)
	} else if resp, err := cli.GetAuthWhoAmIWithResponse(context.Background()); err != nil {
		t.errorf("%s", err)
		t.navRoot(viewContext)
	} else if resp.StatusCode() == http.StatusOK {
		t.client = cli
		if streamClient, err := client.New(client.WithTimeout(0)); err != nil {
			t.errorf("new stream client: %s", err)
			t.navRoot(viewContext)
		} else {
			t.streamClient = streamClient
			t.user = resp.JSON200.Name
			t.reconnect()
			if resp.JSON200.RawGrant == "heartbeat" {
				// this user is only granted the relay view: root the
				// navigation stack on the context view so ESC offers to
				// connect elsewhere.
				t.resetStack(viewContext)
				t.nav(viewRelay)
			}
		}
	} else {
		t.navRoot(viewContext)
	}
}

func (t *App) runEventReader() {
	<-t.restartC
	for {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		evReader, err := t.streamClient.NewGetEvents().SetSelector(t.Selector).SetLimit(0).WithReplay().GetReader(ctx)
		if err != nil {
			//t.errorf("new reader: %s", err)
			if t.exitFlag.Load() {
				return
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}

		err = t.do(evReader)
		_ = evReader.Close()
		if t.exitFlag.Load() {
			return
		}
		if err != nil {
			t.errorf("do with reader: %s", err)
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func (t *App) do(evReader event.ReadCloser) error {
	var (
		data *clusterdump.Data

		eventC = make(chan event.Event, 100)
		dataC  = make(chan *clusterdump.Data)

		nextEventID uint64

		wg = sync.WaitGroup{}
	)

	defer wg.Wait()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(eventC)

		for {
			ev, err := evReader.Read()
			if err != nil {
				t.errC <- err
				return
			}
			eventC <- *ev
		}
	}()

	if a, ok := evReader.(event.ServedByGetter); ok {
		servedBy := a.GetServedBy()
		data = clusterdump.NewData(servedBy)
	} else {
		return fmt.Errorf("event reader does not implement GetServedByer")
	}

	cdata := msgbus.NewClusterData(data)
	wg.Add(1)
	go func(d *clusterdump.Data) {
		defer wg.Done()
		// The cluster snapshot the views read is published from the tview
		// loop: the views also read it from the key handlers, which run
		// there, with no ordering against this goroutine.
		t.app.QueueUpdateDraw(func() {
			t.Current = *d
			t.Nodename = data.Daemon.Nodename
			t.updateHead()
			t.updateObjects()
		})
		// show data when new data published on dataC
		for d := range dataC {
			t.app.QueueUpdateDraw(func() {
				t.Current = *d
				t.Nodename = data.Daemon.Nodename
				t.eventCount++
				// TODO: detect if t.updateInstanceView and t.updateConfigView need to be called (config mtime change, ...)
				t.refreshView()
			})
		}
	}(data.DeepCopy())

	defer close(dataC)

	ticker := time.NewTicker(t.displayInterval)
	defer ticker.Stop()
	changes := false
	for {
		select {
		case <-t.restartC:
			_ = evReader.Close()
		case err := <-t.errC:
			return err
		case e := <-eventC:
			if t.isInEventView.Load() {
				// Never block the event pipeline on the events view: it stops
				// draining as soon as the user leaves it, and a blocked send
				// here deadlocks the whole application.
				select {
				case t.events <- e:
				default:
				}
			}
			if nextEventID == 0 {
				nextEventID = e.ID
			} else if e.ID != nextEventID {
				err := fmt.Errorf("broken event chain: received event id %d, expected %d", e.ID, nextEventID)
				t.errorf("%s", err)
				return err
			}
			nextEventID++
			changes = true
			msg, err := msgbus.EventToMessage(e)
			if err != nil {
				t.errorf("EventToMessage event id %d %s error: %s", e.ID, e.Kind, err)
				continue
			}
			cdata.ApplyMessage(msg)
		case <-ticker.C:
			if changes {
				dataC <- cdata.DeepCopy()
				changes = false
			} else if t.focusAsync() == viewObject {
				t.app.QueueUpdateDraw(func() {
					s := fmt.Sprint(time.Now().Truncate(time.Second).Sub(t.lastDraw.Truncate(time.Second)))
					t.objects.SetCell(2, 1, tview.NewTableCell(s).SetSelectable(false))
				})
			}
		}
	}
}

func (t *App) paths() []string {
	paths := make([]string, len(t.Current.Cluster.Object))
	i := 0
	for path := range t.Current.Cluster.Object {
		paths[i] = path
		i += 1
	}
	sort.Strings(paths)
	return paths

}

func (t *App) toggleRID(path, node, rid string) bool {
	key := [3]string{path, node, rid}
	if _, ok := t.selectedRIDs[key]; ok {
		delete(t.selectedRIDs, key)
		return false
	} else {
		t.selectedRIDs[key] = nil
		t.resetSelectedPaths()
		t.resetSelectedNodes()
		t.resetSelectedInstances()
		return true
	}
}

func (t *App) toggleInstance(path, node string) bool {
	key := [2]string{path, node}
	if _, ok := t.selectedInstances[key]; ok {
		delete(t.selectedInstances, key)
		return false
	} else {
		t.selectedInstances[key] = nil
		t.resetSelectedPaths()
		t.resetSelectedNodes()
		t.resetSelectedRIDs()
		return true
	}
}

func (t *App) togglePath(key string) bool {
	if _, ok := t.selectedPaths[key]; ok {
		delete(t.selectedPaths, key)
		return false
	} else {
		t.selectedPaths[key] = nil
		t.resetSelectedInstances()
		t.resetSelectedNodes()
		t.resetSelectedRIDs()
		return true
	}
}

func (t *App) toggleNode(key string) bool {
	if _, ok := t.selectedNodes[key]; ok {
		delete(t.selectedNodes, key)
		return false
	} else {
		t.selectedNodes[key] = nil
		t.resetSelectedInstances()
		t.resetSelectedPaths()
		t.resetSelectedRIDs()
		return true
	}
}

func (t *App) resetSelectedRIDs() {
	if len(t.selectedRIDs) == 0 {
		return
	}
	t.selectedRIDs = make(map[[3]string]any)
	if t.flex.GetItemCount() < 2 {
		return
	}
	primitive := t.flex.GetItem(1)
	table, ok := primitive.(*tview.Table)
	if !ok {
		return
	}
	if table.GetCell(0, 0).Text != "RID" {
		return
	}
	for i := 1; i < table.GetRowCount(); i += 1 {
		table.GetCell(i, 0).SetBackgroundColor(colorNone)
	}
}

func (t *App) resetSelectedNodes() {
	if len(t.selectedNodes) == 0 {
		return
	}
	t.selectedNodes = make(map[string]any)
	for j := t.firstInstanceCol; j < t.objects.GetColumnCount(); j += 1 {
		t.objects.GetCell(0, j).SetBackgroundColor(colorNone)
	}
}

func (t *App) resetSelectedInstances() {
	if len(t.selectedInstances) == 0 {
		return
	}
	t.selectedInstances = make(map[[2]string]any)
	for i := 1; i < t.objects.GetRowCount(); i += 1 {
		for j := t.firstInstanceCol; j < t.objects.GetColumnCount(); j += 1 {
			t.objects.GetCell(i, j).SetBackgroundColor(colorNone)
		}
	}
}

func (t *App) resetSelectedPaths() {
	if len(t.selectedPaths) == 0 {
		return
	}
	t.selectedPaths = make(map[string]any)
	for i := 1; i < t.objects.GetRowCount(); i += 1 {
		t.objects.GetCell(i, 0).SetBackgroundColor(colorNone)
	}
}

func (t *App) isResourceSelected(path, node, rid string) bool {
	_, ok := t.selectedRIDs[[3]string{path, node, rid}]
	return ok
}

func (t *App) isInstanceSelected(path, node string) bool {
	_, ok := t.selectedInstances[[2]string{path, node}]
	return ok
}

func (t *App) isPathSelected(path string) bool {
	_, ok := t.selectedPaths[path]
	return ok
}

// nodeByCol returns the node a column of the objects table is about, or an
// empty string when the column is not one of a node.
//
// What ties a cell to a node is the position of its column, not the text of
// the column header: that text is abbreviated to what tells the nodes apart,
// so reading it back would name a node the cluster does not have.
func (t *App) nodeByCol(col int) string {
	i := col - t.firstInstanceCol
	nodes := t.Current.Cluster.Config.Nodes
	if i < 0 || i >= len(nodes) {
		return ""
	}
	return nodes[i]
}

func (t *App) isNodeSelected(node string) bool {
	_, ok := t.selectedNodes[node]
	return ok
}

func (t *App) cleanCommand() {
	// the command input took the errors bar place: give it back
	t.flex.RemoveItem(t.command)
	t.flex.AddItem(t.errs, 1, 0, false)
	t.command = nil
	t.focused = false
	if !t.isOnConfirmation {
		t.app.SetFocus(t.body())
	}
}

func (t *App) onRuneColumn(event *tcell.EventKey) {

	if t.command != nil {
		t.cleanCommand()
		return
	}
	mainStyle := tcell.StyleDefault.Background(colorHead2).Foreground(tcell.ColorWhite)
	selectedStyle := tcell.StyleDefault.Background(tcell.ColorWhite).Foreground(colorHead2)
	t.command = tview.NewInputField().
		SetLabel(":").
		SetFieldWidth(0).
		SetFieldBackgroundColor(colorHead3).
		SetAutocompleteStyles(colorHead2, mainStyle, selectedStyle).
		SetAutocompleteFunc(func(currentText string) (entries []string) {
			completions := t.getCompletions(currentText)
			slices.Sort(completions)
			return completions
		}).
		SetDoneFunc(func(key tcell.Key) {
			text := strings.TrimSpace(t.command.GetText())
			var action string
			args := strings.Fields(text)
			if len(args) > 0 {
				action = args[0]
			}

			switch key {
			case tcell.KeyEnter:
				switch action {
				case "":
					t.cleanCommand()
				case "quit", "q":
					t.stop()
				case "connect":
					t.cleanCommand()
					t.nav(viewContext)
				case "go":
					if len(args) < 2 {
						t.errorf("not enough arguments: go <to>")
						return
					}
					switch args[1] {
					case "sec":
						t.cleanCommand()
						t.setFilter("*/sec/*")
						return
					case "cfg":
						t.cleanCommand()
						t.setFilter("*/cfg/*")
						return
					case "usr":
						t.cleanCommand()
						t.setFilter("*/usr/*")
						return
					case "svc":
						t.cleanCommand()
						t.setFilter("*/svc/*")
						return
					case "vol":
						t.cleanCommand()
						t.setFilter("*/vol/*")
						return
					case "pool":
						t.cleanCommand()
						t.nav(viewPool)
						return
					case "network", "net":
						t.cleanCommand()
						t.nav(viewNetwork)
						return
					case "relay":
						t.cleanCommand()
						t.nav(viewRelay)
						return
					default:
						t.cleanCommand()
						t.errorf("unknown go target: %s", args[1])
						return
					}
				case "do":
					if len(args) < 2 {
						t.errorf("not enough arguments: do <action>")
						return
					}
					t.cleanCommand()
					switch {
					case len(t.selectedRIDs) > 0:
						runDo(t, "resource", doResource, args[1:], t.selectedRIDs)
					case len(t.selectedPaths) > 0:
						runDo(t, "object", doObject, args[1:], t.selectedPaths)
					case len(t.selectedInstances) > 0:
						runDo(t, "instance", doInstance, args[1:], t.selectedInstances)
					case len(t.selectedNodes) > 0:
						runDo(t, "node", doNode, args[1:], t.selectedNodes)
					default:
						row, col := t.objects.GetSelection()
						switch {
						case t.focus() == viewInstance && row > 1:
							if table, ok := t.body().(*tview.Table); ok {
								row, col := table.GetSelection()
								rid := table.GetCell(row, col).Text
								selection := make(map[[3]string]any)
								selection[[3]string{t.viewPath.String(), t.viewNode, rid}] = nil
								runDo(t, "resource", doResource, args[1:], selection)
							}
						case row == 0 && col == 1:
							runDo(t, "cluster", doCluster, args[1:], selCluster{})
						case row == 0 && col >= t.firstInstanceCol:
							node := t.nodeByCol(col)
							selection := make(map[string]any)
							selection[node] = nil
							runDo(t, "node", doNode, args[1:], selection)
						case row >= t.firstObjectRow && col == 0:
							path := t.objects.GetCell(row, 0).Text
							selection := make(map[string]any)
							selection[path] = nil
							runDo(t, "object", doObject, args[1:], selection)
						case row >= t.firstObjectRow && col >= t.firstInstanceCol:
							path := t.objects.GetCell(row, 0).Text
							node := t.nodeByCol(col)
							selection := make(map[[2]string]any)
							selection[[2]string{path, node}] = nil
							runDo(t, "instance", doInstance, args[1:], selection)
						}
					}
				default:
					if strings.HasPrefix(action, "/") {
						t.cleanCommand()
						t.setFilter(action[1:])
						return
					}
					t.cleanCommand()
					t.errorf("unknown command: %s", action)
				}
			case tcell.KeyEscape:
				t.cleanCommand()
			}
		})
	t.flex.RemoveItem(t.errs)
	t.flex.AddItem(t.command, 1, 0, true)
	t.app.SetFocus(t.command)
	t.focused = true
}

func (t *App) setFilter(s string) {
	t.Frame.Selector = s
	t.reconnect()
}

func (t *App) confirmAction(action func(), messages ...string) {
	t.isOnConfirmation = true
	t.focused = true
	oldFocus := t.app.GetFocus()

	grid := tview.NewGrid().
		SetRows(0, 12, 0).
		SetColumns(0, 110, 0)

	grid.SetBackgroundColor(tcell.ColorBlack)

	confirmFlex := tview.NewFlex().SetDirection(tview.FlexRow)
	confirmFlex.SetBorder(true).SetTitle("Confirm action").SetTitleAlign(tview.AlignLeft)
	confirmFlex.SetBackgroundColor(tcell.ColorBlack)

	grid.AddItem(confirmFlex, 1, 1, 1, 1, 0, 0, true)

	clean := func() {
		t.app.SetRoot(t.flex, true)
		if oldFocus != nil && t.focus() != viewObject {
			t.app.SetFocus(oldFocus)
		} else {
			t.app.SetFocus(t.body())
		}
		t.isOnConfirmation = false
		t.focused = false
	}

	confirmText := tview.NewTextView().
		SetDynamicColors(true).
		SetWrap(true)
	confirmText.SetBorder(false)
	confirmText.SetBorderPadding(1, 0, 1, 0)
	confirmFlex.SetBackgroundColor(tcell.ColorBlack)

	messageId := 1

	showMessage := func() {
		confirmText.Clear()
		for i := 0; i < messageId; i++ {
			if i >= len(messages) {
				break
			}
			fmt.Fprintf(confirmText, "[yellow]%s\n\n", messages[i])
		}
	}

	buttonFlex := tview.NewFlex().SetDirection(tview.FlexColumn)
	buttonFlex.SetBackgroundColor(tcell.ColorRed)

	confirmButton := tview.NewTextView().
		SetTextAlign(tview.AlignCenter).
		SetText("Confirm").
		SetDynamicColors(false)
	confirmButton.SetBackgroundColor(tcell.ColorRed)
	confirmButton.SetTextColor(tcell.ColorBlack)
	confirmButton.SetBorderPadding(0, 0, 1, 1)

	confirmFlex.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyESC:
			clean()
			return nil
		case tcell.KeyEnter:
			if messageId < len(messages) {
				messageId++
				showMessage()
				return nil
			}
			clean()
			action()
			return nil
		}
		return event
	})

	showMessage()

	filler := tview.NewTextView().
		SetDynamicColors(false).
		SetText("")
	filler.SetBackgroundColor(tcell.ColorBlack)
	filler.SetTextColor(tcell.ColorBlack)
	filler.SetBorderPadding(0, 0, 1, 1)

	buttonFlex.AddItem(filler, 0, 1, false)
	buttonFlex.AddItem(confirmButton, 0, 1, true)
	buttonFlex.AddItem(filler, 0, 1, false)

	confirmFlex.AddItem(confirmText, 0, 1, false)
	confirmFlex.AddItem(buttonFlex, 1, 0, true)

	pages := tview.NewPages()
	pages.AddPage("base", t.flex, true, true)
	pages.AddPage("confirm", grid, true, true)

	t.app.SetRoot(pages, true)
	t.app.SetFocus(confirmFlex)
}

func (t *App) askInput(title string, onEnter func(inputValues ...string) bool, inputsData ...AskInputData) {
	t.focused = true
	oldFocus := t.app.GetFocus()

	filler := tview.NewTextView().
		SetDynamicColors(false).
		SetText("")
	filler.SetBackgroundColor(tcell.ColorBlack)
	filler.SetTextColor(tcell.ColorBlack)
	filler.SetBorderPadding(0, 0, 1, 1)

	rowSize := (len(inputsData) + 1) * 2

	grid := tview.NewGrid().
		SetRows(0, rowSize+2, 0).
		SetColumns(0, 45, 0)

	flex := tview.NewFlex().SetDirection(tview.FlexRow)
	flex.SetTitle(title).SetTitleAlign(tview.AlignLeft).
		SetBorder(true)
	flex.SetBackgroundColor(tcell.ColorBlack)

	grid.AddItem(flex, 1, 1, 1, 1, 0, 0, true)
	grid.SetBackgroundColor(tcell.ColorBlack)

	clean := func() {
		t.focused = false
		t.app.SetRoot(t.flex, true)
		if oldFocus != nil {
			t.app.SetFocus(oldFocus)
		} else {
			t.app.SetFocus(t.flex.GetItem(1))
		}
	}

	inputFlex := tview.NewFlex().SetDirection(tview.FlexRow)
	inputFlex.SetBackgroundColor(tcell.ColorBlack)

	for i, inputData := range inputsData {
		inputField := tview.NewInputField().
			SetLabel(inputData.label + ": ").
			SetText(inputData.defaultText).
			SetFieldBackgroundColor(tcell.ColorDarkGray)
		inputField.SetFieldTextColor(tcell.ColorBlack)

		centerFlex := tview.NewFlex().SetDirection(tview.FlexColumn)
		centerFlex.SetBackgroundColor(tcell.ColorBlack)
		centerFlex.AddItem(filler, 0, 1, false)
		centerFlex.AddItem(inputField, 0, 2, i == 0)
		centerFlex.AddItem(filler, 0, 1, false)

		inputFlex.AddItem(centerFlex, 2, 0, i == 0)
	}

	selected := 0

	mod := func(a, b int) int {
		return ((a % b) + b) % b
	}

	flex.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyESC:
			clean()
			return nil
		case tcell.KeyEnter:
			inputValues := make([]string, inputFlex.GetItemCount())
			for i := 0; i < inputFlex.GetItemCount(); i++ {
				if centerFlex, ok := inputFlex.GetItem(i).(*tview.Flex); ok {
					if inputField, ok := centerFlex.GetItem(1).(*tview.InputField); ok {
						inputValues[i] = inputField.GetText()
					}
				}
			}
			clean()
			if !onEnter(inputValues...) {
				t.askInput(title, onEnter, inputsData...)
			}
			return nil
		case tcell.KeyUp, tcell.KeyDown, tcell.KeyTab:
			direction := map[tcell.Key]int{tcell.KeyUp: -1, tcell.KeyDown: 1, tcell.KeyTab: 1}[event.Key()]
			selected = mod(selected+direction, inputFlex.GetItemCount())
			centerFlex := inputFlex.GetItem(selected).(*tview.Flex)
			t.app.SetFocus(centerFlex.GetItem(1))
			return nil
		default:
		}
		return event
	})

	flex.AddItem(filler, 0, 1, false)
	flex.AddItem(inputFlex, len(inputsData)*2, 0, true)
	flex.AddItem(filler, 0, 1, false)

	pages := tview.NewPages()
	pages.AddPage("base", t.flex, true, true)
	pages.AddPage("input", grid, true, true)

	t.app.SetRoot(pages, true)
	t.app.SetFocus(flex)
}

// actionNodeDaemon runs the daemon subcommand named by the first word.
func (t *App) actionNodeDaemon(nodes map[string]any, words []string) {
	if len(words) != 1 || words[0] != "restart" {
		t.errorf("unknown node daemon action: %s", strings.Join(words, " "))
		return
	}
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for node, _ := range nodes {
		answers.node(node)(t.client.PostDaemonRestartWithResponse(ctx, node))
	}
}

func (t *App) actionNodeDrain(nodes map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for node, _ := range nodes {
		answers.node(node)(t.client.PostPeerActionDrainWithResponse(ctx, node))
	}
}

func (t *App) actionNodeFreeze(nodes map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for node, _ := range nodes {
		answers.node(node)(t.client.PostPeerActionFreezeWithResponse(ctx, node, nil))
	}
}

func (t *App) actionNodeUnfreeze(nodes map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for node, _ := range nodes {
		answers.node(node)(t.client.PostPeerActionUnfreezeWithResponse(ctx, node, nil))
	}
}

func (t *App) actionAbort(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionAbortWithResponse(ctx, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionRestart(paths map[string]any, body *api.PostObjectActionRestart) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionRestartWithResponse(ctx, p.Namespace, p.Kind, p.Name, *body))
	}
}

func (t *App) actionInstanceRefresh(keys map[[2]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionStatusWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionInstanceRestart(keys map[[2]string]any, params *api.PostInstanceActionRestartParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionRestartWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionInstanceStart(keys map[[2]string]any, params *api.PostInstanceActionStartParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionStartWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionInstanceClear(keys map[[2]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceClearWithResponse(ctx, node, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionInstanceStop(keys map[[2]string]any, params *api.PostInstanceActionStopParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionStopWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

// actionInstanceShutdown stops the instances selected, their standby resources
// included, which a stop leaves up.
func (t *App) actionInstanceShutdown(keys map[[2]string]any, params *api.PostInstanceActionShutdownParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionShutdownWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

// actionInstanceUnstop lowers the flags a stop raised on the instances
// selected and on their resources, and starts nothing: the start is left to
// the daemon.
func (t *App) actionInstanceUnstop(keys map[[2]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionUnstopWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionInstanceProvision(keys map[[2]string]any, params *api.PostInstanceActionProvisionParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionProvisionWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionInstanceUnprovision(keys map[[2]string]any, params *api.PostInstanceActionUnprovisionParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionUnprovisionWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionInstanceFreeze(keys map[[2]string]any, params *api.PostInstanceActionFreezeParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionFreezeWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionInstanceUnfreeze(keys map[[2]string]any, params *api.PostInstanceActionUnfreezeParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, node)(t.client.PostInstanceActionUnfreezeWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, params))
	}
}

// actionInstanceSwitch switches the objects to the instances selected, which
// is what a takeover is too.
func (t *App) actionInstanceSwitch(keys map[[2]string]any, flags *api.PostObjectActionSwitch) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	m := make(map[string][]string)
	for key, _ := range keys {
		path := key[0]
		node := key[1]
		if l, ok := m[path]; ok {
			l = append(l, node)
			m[path] = l
		} else {
			l = append([]string{}, node)
			m[path] = l
		}
	}
	for path, nodes := range m {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		body := *flags
		body.Destination = nodes
		answers.object(p, "")(t.client.PostObjectActionSwitchWithResponse(ctx, p.Namespace, p.Kind, p.Name, body))
	}
}

func groupByInstance(in map[[3]string]any) map[[2]string][]string {
	out := make(map[[2]string][]string)
	for key := range in {
		k := [2]string{key[0], key[1]}
		rid := key[2]
		if l, ok := out[k]; ok {
			l = append(l, rid)
			out[k] = l
		} else {
			l := []string{rid}
			out[k] = l
		}
	}
	return out
}

func (t *App) actionResourceRestart(keys map[[3]string]any, flags *api.PostInstanceActionRestartParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		params := *flags
		params.Rid = &rid
		answers.object(p, node)(t.client.PostInstanceActionRestartWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

func (t *App) actionResourceEnable(keys map[[3]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		unset := make(api.InQueryUnsets, len(rids))
		for i, rid := range rids {
			unset[i] = rid + ".disable"
		}
		params := api.PatchObjectConfigParams{Unset: &unset}
		answers.object(p, "")(t.client.PatchObjectConfigWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params))
	}
}

func (t *App) actionResourceDisable(keys map[[3]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		set := make(api.InQuerySets, len(rids))
		for i, rid := range rids {
			set[i] = rid + ".disable=true"
		}
		params := api.PatchObjectConfigParams{Set: &set}
		answers.object(p, "")(t.client.PatchObjectConfigWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params))
	}
}

// actionResourceRun runs the tasks selected. The run is confirmed for the
// task asking a confirmation, the TUI having no prompt to answer it with.
func (t *App) actionResourceRun(keys map[[3]string]any, flags *api.PostInstanceActionRunParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		confirm := true
		params := *flags
		params.Rid = &rid
		params.Confirm = &confirm
		answers.object(p, node)(t.client.PostInstanceActionRunWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

// actionResourceProvision provisions the resources selected. With
// --state-only, it only marks them provisioned, for resources a sysadmin
// provisioned by hand.
func (t *App) actionResourceProvision(keys map[[3]string]any, flags *api.PostInstanceActionProvisionParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		params := *flags
		params.Rid = &rid
		answers.object(p, node)(t.client.PostInstanceActionProvisionWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

// actionResourceUnprovision unprovisions the resources selected. With
// --state-only, it only marks them unprovisioned.
func (t *App) actionResourceUnprovision(keys map[[3]string]any, flags *api.PostInstanceActionUnprovisionParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}

		rid := strings.Join(rids, ",")
		params := *flags
		params.Rid = &rid
		answers.object(p, node)(t.client.PostInstanceActionUnprovisionWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

func (t *App) actionResourceStart(keys map[[3]string]any, flags *api.PostInstanceActionStartParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		params := *flags
		params.Rid = &rid
		answers.object(p, node)(t.client.PostInstanceActionStartWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

func (t *App) actionResourceStop(keys map[[3]string]any, flags *api.PostInstanceActionStopParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		params := *flags
		params.Rid = &rid
		answers.object(p, node)(t.client.PostInstanceActionStopWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

// actionResourceUnstop lowers the flags a stop raised on the resources
// selected, for the daemon to restart them, and leaves the flag of their
// instance.
func (t *App) actionResourceUnstop(keys map[[3]string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for key, rids := range groupByInstance(keys) {
		path := key[0]
		node := key[1]
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		rid := strings.Join(rids, ",")
		params := api.PostInstanceActionUnstopParams{Rid: &rid}
		answers.object(p, node)(t.client.PostInstanceActionUnstopWithResponse(ctx, node, p.Namespace, p.Kind, p.Name, &params))
	}
}

func (t *App) actionStop(paths map[string]any, params *api.PostObjectActionStopParams) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionStopWithResponse(ctx, p.Namespace, p.Kind, p.Name, params))
	}
}

func (t *App) actionPurge(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionPurgeWithResponse(ctx, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionDelete(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionDeleteWithResponse(ctx, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionStart(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionStartWithResponse(ctx, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionProvision(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionProvisionWithResponse(ctx, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionUnprovision(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionUnprovisionWithResponse(ctx, p.Namespace, p.Kind, p.Name, nil))
	}
}

func (t *App) actionFreeze(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionFreezeWithResponse(ctx, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionUnfreeze(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionUnfreezeWithResponse(ctx, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionSwitch(paths map[string]any, body *api.PostObjectActionSwitch) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionSwitchWithResponse(ctx, p.Namespace, p.Kind, p.Name, *body))
	}
}

// actionResize grows the selected volumes.
//
// The size is optional. Naming none asks for the size the volume is already
// configured to hold, which is how a resize that stopped part way is
// finished.
func (t *App) actionResize(paths map[string]any, args []string) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	body := api.PostObjectActionResize{}
	if len(args) > 0 {
		size := args[0]
		body.Size = &size
	}
	params := api.PostObjectActionResizeParams{}
	for path := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionResizeWithResponse(ctx, p.Namespace, p.Kind, p.Name, &params, body))
	}
}

func (t *App) actionGiveback(paths map[string]any) {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	for path, _ := range paths {
		p, err := naming.ParsePath(path)
		if err != nil {
			continue
		}
		answers.object(p, "")(t.client.PostObjectActionGivebackWithResponse(ctx, p.Namespace, p.Kind, p.Name))
	}
}

func (t *App) actionClusterFreeze() {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	answers.node("cluster")(t.client.PostClusterActionFreezeWithResponse(ctx))
}

func (t *App) actionClusterUnfreeze() {
	ctx := context.Background()
	answers := t.newAnswers()
	defer answers.report()
	answers.node("cluster")(t.client.PostClusterActionUnfreezeWithResponse(ctx))
}

func (t *App) onRuneH(event *tcell.EventKey) {
	help := `
 Command mode Shortcuts

   :                    Enter command mode
   /                    Enter filter expression
   ESC                  Exit command mode
   Enter                Apply command to the selected cells

 Selection Shortcuts

   Up,Right,Down,Left   Move cursor
   SPACE                Select the cell
   ESC                  Reset selection
   Ctrl-a               Invert object selection

 Misc Shortcuts

   c                    Show cluster, node or object configuration
   e                    Edit cluster, node or object configuration
   h                    Show this help
   l                    Show cluster, node, object or instance logs
   q                    Quit
   r                    Refresh the instance status
   t                    Enter the container (dedicated session)
   T                    Enter the container (shared session)
   Enter                Drill down the selected item
   ESC                  Close popup

 Commands:

   connect              Connect to another cluster

   do <action>

     cluster actions:
       freeze, unfreeze

     object actions:
       abort, delete, freeze, giveback, provision, purge, resize [<size>],
       start, stop, switch, unfreeze, unprovision, restart  

     instance actions:
       clear, freeze, provision, refresh, restart, shutdown, start, stop,
       switch, takeover, unfreeze, unprovision, unstop

     resource actions:
       disable, enable, provision, restart, run, start, stop, unprovision,
       unstop

     node actions:
       drain freeze, unfreeze

   go <to>

     sec, cfg, vol, pool, net, relay
`
	if t.help != nil {
		return
	}

	savedMount := t.mounted
	savedFocus := t.app.GetFocus()

	v := tview.NewTextView().
		SetScrollable(true).
		SetDynamicColors(true).
		SetText(help)
	v.SetBorder(true).
		SetTitle("Help").
		SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
			switch event.Key() {
			case tcell.KeyESC:
				t.help = nil
				t.remount(savedMount)
				t.app.SetFocus(savedFocus)
			}
			return event
		})
	t.flex.Clear()
	t.flex.AddItem(v, 0, 1, true)
	t.app.SetFocus(v)
	t.help = v
}

func (t *App) updateLogTextView() {
	title := func() string {
		switch {
		case !t.viewPath.IsZero() && t.viewNode != "":
			return fmt.Sprintf("%s@%s log", t.viewPath, t.viewNode)
		case !t.viewPath.IsZero():
			return fmt.Sprintf("%s log", t.viewPath)
		case t.viewNode != "":
			return fmt.Sprintf("%s log", t.viewNode)
		default:
			return ""
		}
	}

	t.textView.SetTitle(title())
	t.textView.SetDynamicColors(true)
	t.textView.Clear()

	// Follow the tail. TextView.ScrollToEnd() writes unlocked fields, so it
	// belongs here, on the tview loop, not in the changed handler which tview
	// calls from a goroutine of its own. Once set, the flag survives the
	// writes: only the user scrolling up clears it.
	t.textView.ScrollToEnd()

	// The log readers write into the text view from their own goroutine, and
	// writing does not refresh the screen. Application.Draw() is the one call
	// tview allows from a changed handler.
	t.textView.SetChangedFunc(func() { t.app.Draw() })

	var nodes []string
	if t.viewNode != "" {
		// instance or node logs
		nodes = []string{t.viewNode}
	} else if !t.viewPath.IsZero() {
		// object logs
		path := t.viewPath.String()
		for node, nodeData := range t.Current.Cluster.Node {
			if _, ok := nodeData.Instance[path]; ok {
				nodes = append(nodes, node)
			}
		}
	} else {
		// cluster logs
		for node, _ := range t.Current.Cluster.Node {
			nodes = append(nodes, node)
		}
	}

	// Opening the log readers is a blocking daemon call, served on the
	// connection the event stream is served on. That stream is only drained by
	// the goroutine feeding QueueUpdateDraw, which waits for the tview loop:
	// opening the readers here would deadlock the application.
	go t.streamLogs(nodes, t.viewPath, tview.ANSIWriter(t.textView))
}

// streamLogs opens a log reader per node and streams them, merged, into w. It
// runs outside of the tview loop.
func (t *App) streamLogs(nodes []string, path naming.Path, w io.Writer) {
	lines := 50
	follow := true

	streams := make([]logreader.NodeStream, 0, len(nodes))
	for i, node := range nodes {
		log := t.streamClient.NewGetLogs(node).
			SetLines(&lines).
			SetFollow(&follow)
		if !path.IsZero() {
			l := naming.Paths{path}.StrSlice()
			log = log.SetPaths(&l)
		}
		reader, err := log.GetReader()
		if err != nil {
			t.errorf("%s", err)
			continue
		}
		if !t.logCloser.Append(reader) {
			// the user left the log view while the readers were opening
			_ = reader.Close()
			return
		}

		streams = append(streams, logreader.NodeStream{
			Node:   node,
			Reader: reader,
			Index:  i,
		})
	}

	if len(streams) == 0 {
		return
	}
	// Use the logreader utility to collect, sort, and display logs.
	// Pass the TUI text view writer as the output.
	logreader.CollectAndSortWithFormat(
		streams,
		w,      // TUI text view writer
		"",     // output format
		follow, // follow mode
	)
}

func (t *App) getConfigUpdatedAt() time.Time {
	path := t.viewPath.String()
	for _, nodeData := range t.Current.Cluster.Node {
		if instanceData, ok := nodeData.Instance[path]; ok {
			if instanceData.Config == nil {
				continue
			}
			return instanceData.Config.UpdatedAt
		}
	}
	return time.Time{}
}

func (t *App) skipIfConfigNotUpdated() bool {
	if updatedAt := t.getConfigUpdatedAt(); updatedAt.IsZero() {
		t.errorf("instance config disappeared")
		return true
	} else if !updatedAt.After(t.lastUpdatedAt) {
		return true
	} else {
		t.lastUpdatedAt = updatedAt
		return false
	}
}

func (t *App) skipIfInstanceNotUpdated() bool {
	if nodeData, ok := t.Current.Cluster.Node[t.viewNode]; !ok {
		t.errorf("node config disappeared")
		return true
	} else if instanceData, ok := nodeData.Instance[t.viewPath.String()]; !ok {
		t.errorf("instance config disappeared")
		return true
	} else if instanceData.Config != nil && instanceData.Config.UpdatedAt.After(t.lastUpdatedAt) {
		t.lastUpdatedAt = instanceData.Config.UpdatedAt
		return false
	} else if instanceData.Status != nil && instanceData.Status.UpdatedAt.After(t.lastUpdatedAt) {
		t.lastUpdatedAt = instanceData.Status.UpdatedAt
		return false
	}
	// no change, skip
	return true
}

func (t *App) onRuneE(event *tcell.EventKey) {
	t.app.Suspend(func() {
		row, col := t.objects.GetSelection()
		if !t.viewPath.IsZero() && t.viewKey != "" {
			cmd := oxcmd.CmdObjectKeyEdit{
				Name: t.viewKey,
			}
			if err := cmd.DoRemote(t.viewPath, t.client); err != nil {
				t.errorf("%s", err)
			}
			return
		}
		switch configTargetFor(t.viewPath, t.viewNode, row, col) {
		case configTargetObject:
			cmd := oxcmd.CmdObjectConfigEdit{}
			if err := cmd.DoRemote(t.viewPath, t.client); err != nil {
				t.errorf("%s", err)
			}
		case configTargetNode:
			cmd := oxcmd.CmdNodeConfigEdit{}
			if err := cmd.DoRemote(t.viewNode, t.client); err != nil {
				t.errorf("%s", err)
			}
		case configTargetCluster:
			cmd := oxcmd.CmdObjectConfigEdit{}
			if err := cmd.DoRemote(naming.Cluster, t.client); err != nil {
				t.errorf("%s", err)
			}
		}
	})
}

func (t *App) onRuneR(event *tcell.EventKey) {
	switch {
	case t.viewPath.IsZero():
		return
	case t.viewNode == "":
		return
	}
	key := [2]string{
		t.viewPath.String(),
		t.viewNode,
	}
	t.actionInstanceRefresh(map[[2]string]any{
		key: nil,
	})
}

func (t *App) onRuneSlash(event *tcell.EventKey) {
	if t.command != nil {
		t.cleanCommand()
		return
	}
	t.command = tview.NewInputField().
		SetLabel("/").
		SetFieldWidth(0).
		SetFieldBackgroundColor(colorHead3).
		SetDoneFunc(func(key tcell.Key) {
			switch key {
			case tcell.KeyEnter:
				text := strings.TrimSpace(t.command.GetText())
				t.setFilter(text)
				t.cleanCommand()
			case tcell.KeyESC:
				t.cleanCommand()
			}
		})
	t.flex.RemoveItem(t.errs)
	t.flex.AddItem(t.command, 1, 0, true)
	t.app.SetFocus(t.command)
	t.focused = true

}

func (t *App) onRuneC(event *tcell.EventKey) {
	t.nav(viewConfig)
}

// onRuneT opens a console session on the container shown, with the terminal
// of the TUI handed to it for the time it lasts.
func (t *App) onRuneT(_ *tcell.EventKey) {
	var (
		result console.Result
		err    error
	)
	t.app.Suspend(func() {
		result, err = t.client.Console(context.Background(), t.viewNode, t.viewPath, t.viewRID, os.Stdin, os.Stdout)
	})
	switch {
	case err != nil:
		t.errorf("%s", err)
	case result.Reason == console.ReasonError:
		t.errorf("%s", result.Text)
	}
}

// configTarget is the configuration the highlighted cell points at.
type configTarget int

const (
	configTargetNone configTarget = iota
	configTargetObject
	configTargetNode
	configTargetCluster
)

// configTargetFor decides which configuration a cell is about.
//
// The precedence is the whole point of it, and the reason it is one
// function rather than a switch written out at each place that needs it.
// An instance cell has both a path and a node, because the selection
// handler sets them from the row and the column independently, and what
// is wanted there is the object's configuration, not the node's. 'c' and
// 'e' each had their own copy of this and disagreed: 'c' showed the node
// configuration for the very cell 'e' would edit the object
// configuration of.
func configTargetFor(path naming.Path, node string, row, col int) configTarget {
	switch {
	case !path.IsZero():
		return configTargetObject
	case node != "":
		return configTargetNode
	case row == 0 && col == 1:
		return configTargetCluster
	default:
		return configTargetNone
	}
}

func (t *App) updateConfigView() {
	row, col := t.objects.GetSelection()
	switch configTargetFor(t.viewPath, t.viewNode, row, col) {
	case configTargetObject:
		t.updateObjectConfigView()
	case configTargetNode:
		t.updateNodeConfigView()
	case configTargetCluster:
		t.updateClusterConfigView()
	}
}

func (t *App) updateClusterConfigView() {
	if !t.lastUpdatedAt.IsZero() {
		return
	}
	t.lastUpdatedAt = time.Now()
	resp, err := t.client.GetClusterConfigFileWithResponse(context.Background(), nil)
	if err != nil {
		return
	}
	if resp.StatusCode() != http.StatusOK {
		return
	}

	// Apply syntax highlighting to the config
	colorizedConfig := commoncmd.ColorizeINI(resp.Body)
	text := tview.Escape(string(colorizedConfig))
	text = translateANSI(text)
	t.textView.SetDynamicColors(true)
	t.textView.Clear()
	t.textView.SetTitle("cluster configuration")
	fmt.Fprint(t.textView, text)
}

func (t *App) updateNodeConfigView() {
	if !t.lastUpdatedAt.IsZero() {
		return
	}
	t.lastUpdatedAt = time.Now()
	params := api.GetNodeConfigFileParams{}
	resp, err := t.client.GetNodeConfigFileWithResponse(context.Background(), t.viewNode, &params)
	if err != nil {
		return
	}
	if resp.StatusCode() != http.StatusOK {
		return
	}

	// Apply syntax highlighting to the config
	colorizedConfig := commoncmd.ColorizeINI(resp.Body)
	text := tview.Escape(string(colorizedConfig))
	text = translateANSI(text)
	t.textView.SetDynamicColors(true)
	t.textView.SetTitle(fmt.Sprintf("%s configuration", t.viewNode))
	t.textView.Clear()
	fmt.Fprint(t.textView, text)
}

func (t *App) updateObjectConfigView() {
	if t.skipIfConfigNotUpdated() {
		return
	}
	params := api.GetObjectConfigFileParams{}
	resp, err := t.client.GetObjectConfigFileWithResponse(context.Background(), t.viewPath.Namespace, t.viewPath.Kind, t.viewPath.Name, &params)
	if err != nil {
		return
	}
	if resp.StatusCode() != http.StatusOK {
		return
	}

	// Apply syntax highlighting to the config
	colorizedConfig := commoncmd.ColorizeINI(resp.Body)
	text := tview.Escape(string(colorizedConfig))
	text = translateANSI(text)
	t.textView.SetDynamicColors(true)
	t.textView.SetTitle(fmt.Sprintf("%s configuration", t.viewPath.String()))
	t.textView.Clear()
	fmt.Fprint(t.textView, text)
}

func (t *App) infof(format string, args ...any) {
	t.printf(tcell.ColorGray, format, args...)
}

func (t *App) warnf(format string, args ...any) {
	t.printf(tcell.ColorOrange, format, args...)
}

func (t *App) errorf(format string, args ...any) {
	t.printf(tcell.ColorRed, format, args...)
}

// printf queues a message for the errors bar. Safe to call from any
// goroutine: the bar is owned by runErrsBar(), the only writer, and it only
// writes from the tview loop.
//
// The send never blocks, so the goroutines feeding the event pipeline are
// never held up by the display. A message dropped because the bar is
// congested is a message nobody had the time to read anyway.
func (t *App) printf(color tcell.Color, format string, args ...any) {
	select {
	case t.errsC <- errsMessage{color: color, text: fmt.Sprintf(format, args...)}:
	default:
	}
}

// runErrsBar displays the messages printf() queues, each of them lingering
// errsLinger before the bar goes back to empty. It owns the errors bar
// primitive: tview.Box.SetBackgroundColor() writes an unlocked field, so it
// has to run on the tview loop, concurrently with nothing.
func (t *App) runErrsBar() {
	show := func(color tcell.Color, text string) {
		t.app.QueueUpdateDraw(func() {
			t.errs.SetBackgroundColor(color)
			t.errs.Clear()
			fmt.Fprint(t.errs, text)
		})
	}
	var lingerC <-chan time.Time
	for {
		select {
		case <-t.stopC:
			return
		case m := <-t.errsC:
			show(m.color, m.text)
			lingerC = time.After(t.errsLinger)
		case <-lingerC:
			lingerC = nil
			show(colorNone, "")
		}
	}
}

func (t *App) createTable(creator CreateTableOptions) {
	if t.focused {
		return
	}
	// tview's table page-up/page-down handlers spin forever on a table that has
	// selection enabled but not a single selectable cell: they use the current
	// selection as the sentinel of their cell scan, and Table.Draw() has already
	// pushed that selection past the last row looking for a selectable cell.
	// Views declaring no selectable column are plain scrollable tables.
	isSelectable := len(creator.selectableColumns) > 0

	v := tview.NewTable()
	v.SetSelectable(isSelectable, isSelectable)
	v.SetTitle(creator.title)

	update := func() {
		t.mount(v)
	}

	for i, title := range creator.titles {
		v.SetCell(0, i, tview.NewTableCell(title).SetTextColor(colorTitle).SetSelectable(false))
	}

	v.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Rune() == 'q' {
			t.stop()
		}
		if creator.capture != nil {
			return creator.capture(event, v)
		}
		return event
	})

	v.SetSelectionChangedFunc(func(row, column int) {
		t.frame().position = Position{row: row, col: column}
	})

	for i, elements := range creator.elementsList {
		row := i + 1
		for j, element := range elements {
			selectable := slices.Contains(creator.selectableColumns, j)
			v.SetCell(row, j, tview.NewTableCell(element).SetSelectable(selectable))
		}
	}

	if isSelectable {
		v.Select(t.frame().position.row, t.frame().position.col)
	}

	tablesDiffer := func(a, b *tview.Table) bool {
		if a.GetColumnCount() != b.GetColumnCount() || a.GetRowCount() != b.GetRowCount() {
			return true
		}

		rows := a.GetRowCount()
		cols := b.GetColumnCount()

		for r := 1; r < rows; r++ {
			for c := 0; c < cols; c++ {
				ac := a.GetCell(r, c)
				bc := b.GetCell(r, c)
				if ac == nil && bc == nil {
					continue
				}
				if ac == nil || bc == nil {
					return true
				}
				if ac.Text != bc.Text {
					return true
				}
			}
		}

		return false
	}

	focusTable, ok := t.app.GetFocus().(*tview.Table)
	isSameTable := ok && focusTable.GetTitle() == v.GetTitle()
	if isSameTable && !tablesDiffer(focusTable, v) {
		return
	}
	if isSameTable && !isSelectable {
		// No selection to restore from the frame cursor: carry the scroll offset over
		// so a refresh does not send the reader back to the first row.
		v.SetOffset(focusTable.GetOffset())
	}
	update()
}

func (t *App) selectedString() string {
	if t.viewNode == "" {
		if t.viewPath.IsZero() {
			return ""
		} else {
			return t.viewPath.String()
		}
	} else {
		if t.viewPath.IsZero() {
			return t.viewNode
		} else {
			return t.viewPath.String() + "@" + t.viewNode
		}
	}
}

func (t *App) reconnect() {
	select {
	case t.restartC <- nil:
	default:
	}
}

func (t *App) stop() {
	t.exitFlag.Store(true)
	t.stopOnce.Do(func() { close(t.stopC) })
	select {
	case t.errC <- nil:
	default:
	}

	t.app.Stop()
}
