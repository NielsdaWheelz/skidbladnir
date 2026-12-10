package sessionui

// The usage page's temporary journey harness. Delete it with the journeys.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

// usageNow is the journeys' clock at their start: Wednesday, in UTC, which is
// also the browser's local zone.
var usageNow = time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)

// usageWorld is what the fixture fleet answers. The server reads it on every
// request, so a change between steps shows in the next answer. FleetID,
// Revision and Machines also build the browser's fleet.Local once, at the start.
type usageWorld struct {
	FleetID  string
	Revision uint64
	// Machines[0] is the browser's own machine, routed to loopback; Machines[1]
	// is the hub. Origins are filled with the fixture's address.
	Machines []fleet.Machine
	Profiles []api.QuotaProfileView
	// Preparations answer GET …/{key}/prepare. A profile without one answers
	// its view and no route.
	Preparations map[string]api.QuotaPreparation
	Outcomes     map[string]string                    // redeem outcome by profile key; "reset" when absent
	History      map[string][]api.UsageHistory        // by machine handle, one page per Days
	Prices       map[string]map[string]api.UsagePrice // by machine handle; a PUT writes here
}

type usageRequest struct {
	Machine, Method, Path string // Path carries the raw query
	Body                  []byte
}

// usageHeld is a request parked on a held route, and the command waiting on it.
type usageHeld struct {
	machine, route string
	release        chan struct{}
	command        int
}

type usageFleet struct {
	t      *testing.T
	server *httptest.Server
	parked chan usageHeld // made outside the bubble: the server sends on it

	mu       sync.Mutex
	world    usageWorld
	requests []usageRequest
	holds    map[[2]string]bool
	fails    map[[2]string]int
}

func (f *usageFleet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	machine, path := r.Header.Get("Skidbladnir-Machine"), r.URL.Path
	var route, key string
	switch suffix, profile := strings.CutPrefix(path, api.QuotaProfilesPath+"/"); {
	case r.Method == http.MethodGet && path == api.QuotaProfilesPath:
		route = "profiles"
	case r.Method == http.MethodGet && profile && strings.HasSuffix(suffix, "/prepare"):
		route, key = "prepare", strings.TrimSuffix(suffix, "/prepare")
	case r.Method == http.MethodPost && profile && strings.HasSuffix(suffix, "/redeem"):
		route, key = "redeem", strings.TrimSuffix(suffix, "/redeem")
	case r.Method == http.MethodGet && path == api.UsageHistoryPath:
		route = "history"
	case r.Method == http.MethodPut && path == api.UsagePricePath:
		route = "price"
	case r.Method == http.MethodGet && path == "/v1/notifications/state":
		route = "notifications"
	}
	f.mu.Lock()
	f.requests = append(f.requests, usageRequest{machine, r.Method, r.URL.RequestURI(), body})
	held := f.holds[[2]string{machine, route}]
	f.mu.Unlock()
	if held {
		release := make(chan struct{})
		f.parked <- usageHeld{machine: machine, route: route, release: release}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	write := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	if status := f.fails[[2]string{machine, route}]; status != 0 {
		write(status, api.Error{Code: "Unavailable", Message: strings.ToLower(http.StatusText(status))})
		return
	}
	world := &f.world
	switch route {
	case "profiles":
		profiles := world.Profiles
		if profiles == nil {
			profiles = []api.QuotaProfileView{}
		}
		write(http.StatusOK, api.QuotaProfiles{Version: api.QuotaProtocol, FleetID: world.FleetID, ConfigRevision: world.Revision, Profiles: profiles})
	case "prepare":
		preparation, ok := world.Preparations[key]
		if !ok {
			i := slices.IndexFunc(world.Profiles, func(p api.QuotaProfileView) bool { return p.Key == key })
			if i < 0 {
				write(http.StatusNotFound, api.Error{Code: "ProfileUnknown", Message: "unknown profile"})
				return
			}
			preparation.View = world.Profiles[i]
		}
		preparation.Version, preparation.FleetID, preparation.ConfigRevision = api.QuotaProtocol, world.FleetID, world.Revision
		write(http.StatusOK, preparation)
	case "redeem":
		write(http.StatusOK, api.QuotaRedeemResult{Version: api.QuotaProtocol, Outcome: cmp.Or(world.Outcomes[key], "reset")})
	case "history":
		days := 30
		if q := r.URL.Query().Get("days"); q != "" {
			days, _ = strconv.Atoi(q)
		}
		pages := world.History[machine]
		i := slices.IndexFunc(pages, func(p api.UsageHistory) bool { return p.Days == days })
		if i < 0 {
			f.t.Errorf("fixture fleet: %s has no %d-day usage history page", machine, days)
			write(http.StatusServiceUnavailable, api.Error{Code: "UsageHistoryUnavailable", Message: "could not read local usage history."})
			return
		}
		page := pages[i]
		page.PriceOverrides = maps.Clone(world.Prices[machine])
		write(http.StatusOK, page)
	case "price":
		var input struct {
			Model string          `json:"model"`
			Price json.RawMessage `json:"price"`
		}
		_ = json.Unmarshal(body, &input)
		change := api.UsagePriceChange{Model: strings.TrimSpace(input.Model)}
		_ = json.Unmarshal(input.Price, &change.Price)
		if world.Prices == nil {
			world.Prices = make(map[string]map[string]api.UsagePrice)
		}
		if world.Prices[machine] == nil {
			world.Prices[machine] = make(map[string]api.UsagePrice)
		}
		if change.Price == nil {
			delete(world.Prices[machine], change.Model)
		} else {
			world.Prices[machine][change.Model] = *change.Price
		}
		write(http.StatusOK, change)
	case "notifications":
		write(http.StatusOK, map[string][]any{"machines": {}})
	default:
		f.t.Errorf("fixture fleet: no route for %s %s on %s", r.Method, r.URL.RequestURI(), machine)
		write(http.StatusBadRequest, api.Error{Code: "InvalidRequest", Message: "invalid request"})
	}
}

type usageDone struct {
	command int
	msg     tea.Msg
}

// usageHarness drives one browser. Every method runs on the journey's goroutine.
type usageHarness struct {
	t      *testing.T
	m      *model
	fleet  *usageFleet
	cancel context.CancelFunc
	view   tea.View // the last View, whose OnMouse a click goes through first
	beside bool

	queue  []tea.Cmd       // issued, not yet started
	next   int             // the last command's number
	done   chan usageDone  // made in the bubble: every command's message
	timers map[int]bool    // started commands waiting on a timer
	held   []usageHeld     // parked requests, in park order
	landed map[int]tea.Msg // held commands that ended before their release
	execs  []string        // refused process starts, as call stacks
}

// usageJourney runs journey against a fresh browser and fixture fleet. The
// server runs outside the synctest bubble and the browser inside it, so the
// clock reads usageNow until advance moves it.
func usageJourney(t *testing.T, world usageWorld, journey func(h *usageHarness)) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "PATH"} {
		t.Setenv(name, t.TempDir())
	}
	// On darwin the desktop opener is /usr/bin/open, which the temporary PATH
	// does not stop, and the exec guard sees only the browser's own context.
	// With no process allowed, a handoff that escapes the guard opens nothing.
	if runtime.GOOS == "darwin" {
		const processes = 7 // RLIMIT_NPROC, which package syscall names only on linux
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(processes, &limit); err != nil {
			t.Fatal(err)
		}
		previous := limit.Cur
		limit.Cur = 0
		if err := syscall.Setrlimit(processes, &limit); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			// Lowering the limit also lowers its maximum to kern.maxprocperuid.
			if err := syscall.Getrlimit(processes, &limit); err != nil {
				t.Fatal(err)
			}
			limit.Cur = min(previous, limit.Max)
			if err := syscall.Setrlimit(processes, &limit); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Setenv("TZ", "UTC")
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	if len(world.Machines) < 2 {
		t.Fatal("the fixture fleet needs a peer for its hub")
	}
	f := &usageFleet{t: t, world: world, parked: make(chan usageHeld, 64), holds: map[[2]string]bool{}, fails: map[[2]string]int{}}
	f.server = httptest.NewUnstartedServer(f)
	// An idle connection would keep a goroutine in the bubble that never blocks durably.
	f.server.Config.SetKeepAlivesEnabled(false)
	f.server.Start()
	defer f.server.Close()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(usageNow.Sub(time.Now()))
		h := newUsageHarness(t, f)
		defer h.finish()
		journey(h)
	})
}

func newUsageHarness(t *testing.T, f *usageFleet) *usageHarness {
	world := f.world
	local := fleet.Local{Machine: world.Machines[0].Machine, Name: world.Machines[0].Name, LocalBearer: "local-bearer",
		FleetID: world.FleetID, ConfigRevision: world.Revision, Bearer: "fleet-bearer", Hub: world.Machines[1].Machine}
	for _, machine := range world.Machines {
		machine.Origin = f.server.URL
		local.Machines = append(local.Machines, machine)
	}
	for _, profile := range world.Profiles {
		local.QuotaProfiles = append(local.QuotaProfiles, profile.QuotaProfile)
	}
	// The client clones the default transport. Its every dial reaches the
	// fixture, including the browser's own machine, which routes to port 7341.
	address, previous := f.server.Listener.Addr().String(), http.DefaultTransport
	http.DefaultTransport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}}
	client := fleetclient.New(t.TempDir(), local)
	http.DefaultTransport = previous

	ctx, cancel := context.WithCancel(context.Background())
	h := &usageHarness{t: t, fleet: f, cancel: cancel, done: make(chan usageDone, 1024), timers: map[int]bool{}, landed: map[int]tea.Msg{}}
	m := &model{
		ground: usageGround(true),
		ctx:    &usageExecGuard{Context: ctx, h: h}, client: client,
		rail:   rail{client: &compositor.Client{}, state: compositor.State{Columns: 120, Rows: 50, Focused: true}},
		cursor: -1, width: 120, height: 50, now: time.Now(), zone: time.UTC,
	}
	m.usageFleet, m.usageRevision = client.QuotaConfigRevision()
	m.initRoster()
	for i := range m.peers {
		peer := &m.peers[i]
		peer.OK, peer.ObservedAt, peer.ReceivedAt = true, m.now, m.now
		peer.Sessions, peer.Profiles = []fleetclient.Session{}, []api.Profile{}
		// A watch that awaits its first revision: refreshInventory reads nothing.
		*m.inventoryLanes[i] = inventoryLane{route: client.CurrentRoute(peer.Machine), watch: &currentWatch{ctx: ctx, cancel: func() {}}}
	}
	h.m = m
	h.view = m.View()
	return h
}

// finish stops the browser's reads and runs out the clock on its ticks, whose
// messages it drops: synctest.Test fails while a bubble goroutine remains.
func (h *usageHarness) finish() {
	h.cancel()
	for _, held := range h.held {
		close(held.release)
	}
	h.held = nil
	for len(h.timers) > 0 {
		delete(h.timers, (<-h.done).command)
	}
}

// usageExecGuard is the browser's context. os/exec asks Done before it starts
// a process; to that caller alone it answers refused, so a handoff such as the
// claude settings address records its call stack. It sees only a command made
// on this context itself, not on one derived from it.
type usageExecGuard struct {
	context.Context
	h *usageHarness
}

var errUsageExec = errors.New("usage harness: process start refused")

func (g *usageExecGuard) Done() <-chan struct{} {
	if !usageExecCaller() {
		return g.Context.Done()
	}
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	var stack []string
	for {
		frame, more := frames.Next()
		stack = append(stack, frame.Function)
		if !more {
			break
		}
	}
	g.h.execs = append(g.h.execs, strings.Join(stack, " < "))
	refused := make(chan struct{})
	close(refused)
	return refused
}

func (g *usageExecGuard) Err() error {
	if usageExecCaller() {
		return errUsageExec
	}
	return g.Context.Err()
}

func usageExecCaller() bool {
	pcs := make([]uintptr, 4)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	for {
		frame, more := frames.Next()
		if frame.Function == "os/exec.(*Cmd).Start" {
			return true
		}
		if !more {
			return false
		}
	}
}

// usageGround is settled from a dark terminal's colours when raised, else it
// is the plain ground of a terminal that does not report them.
func usageGround(raised bool) ground {
	g := ground{profile: colorprofile.TrueColor, pigments: plainPigments}
	g.ink, g.base = color.NRGBA{0xE6, 0xE1, 0xD6, 0xff}, color.NRGBA{0x1C, 0x1B, 0x19, 0xff}
	g.settle(raised)
	return g
}

// update sends one message through the browser as the program does: a mouse
// message first reaches the last view's OnMouse.
func (h *usageHarness) update(msg tea.Msg) {
	if mouse, ok := msg.(tea.MouseMsg); ok {
		h.queue = append(h.queue, h.view.OnMouse(mouse))
	}
	_, cmd := h.m.Update(msg)
	if h.m.rail.err != nil {
		h.t.Fatalf("the browser read tmux: %v", h.m.rail.err)
	}
	h.view = h.m.View()
	h.queue = append(h.queue, cmd)
}

// settle starts queued commands one at a time, in issue order. A command runs
// until it returns or its request parks on a held route; its message goes
// through Update before the next command starts. A Batch or Sequence is
// replaced by its commands. A tick waits on the bubble's clock for advance.
func (h *usageHarness) settle() {
	for len(h.queue) > 0 {
		cmd := h.queue[0]
		h.queue = h.queue[1:]
		if cmd == nil {
			continue
		}
		h.next++
		id := h.next
		go func() { h.done <- usageDone{id, cmd()} }()
		switch runtime.FuncForPC(reflect.ValueOf(cmd).Pointer()).Name() {
		case "charm.land/bubbletea/v2.Tick.func1", "charm.land/bubbletea/v2.Every.func1":
			h.timers[id] = true
			continue
		}
		if msg, done := h.wait(id); done {
			h.deliver(msg)
		}
	}
}

// wait returns the command's message, or false once its request parks.
func (h *usageHarness) wait(id int) (tea.Msg, bool) {
	for {
		select {
		case d := <-h.done:
			if d.command == id {
				return d.msg, true
			}
			if !slices.ContainsFunc(h.held, func(held usageHeld) bool { return held.command == d.command }) {
				h.t.Fatalf("command %d answered while command %d ran", d.command, id)
			}
			h.landed[d.command] = d.msg // cancelled while held: delivered at its release
		case held := <-h.fleet.parked:
			held.command = id
			h.held = append(h.held, held)
			return nil, false
		}
	}
}

func (h *usageHarness) deliver(msg tea.Msg) {
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		h.queue = slices.Concat(msg, h.queue)
	case tea.QuitMsg:
		h.t.Fatal("the browser quit")
	default:
		if v := reflect.ValueOf(msg); v.Type().String() == "tea.sequenceMsg" {
			h.queue = slices.Concat(v.Convert(reflect.TypeFor[[]tea.Cmd]()).Interface().([]tea.Cmd), h.queue)
			return
		}
		h.update(msg)
	}
}

// press types each key and settles after it. Names are bubble tea's: "U",
// "enter", "esc", "tab", "up", "pgdown", "ctrl+r", "shift+tab", "?", "1".
func (h *usageHarness) press(keys ...string) {
	for _, name := range keys {
		key, rest := tea.KeyPressMsg{}, name
		for _, modifier := range []struct {
			prefix string
			mod    tea.KeyMod
		}{{"ctrl+", tea.ModCtrl}, {"alt+", tea.ModAlt}, {"shift+", tea.ModShift}} {
			if after, ok := strings.CutPrefix(rest, modifier.prefix); ok {
				key.Mod, rest = key.Mod|modifier.mod, after
			}
		}
		named := map[string]rune{"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEscape, "backspace": tea.KeyBackspace,
			"delete": tea.KeyDelete, "space": tea.KeySpace, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft,
			"right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd}
		if code, ok := named[rest]; ok {
			key.Code = code
		} else if runes := []rune(rest); len(runes) == 1 {
			key.Code = runes[0]
			if key.Mod == 0 {
				key.Text = rest
			}
			if unicode.IsUpper(key.Code) {
				key.Code, key.ShiftedCode, key.Mod = unicode.ToLower(key.Code), key.Code, key.Mod|tea.ModShift
			}
		} else {
			h.t.Fatalf("unknown key %q", name)
		}
		if key.Code == tea.KeySpace && key.Mod == 0 {
			key.Text = " "
		}
		h.update(key)
		h.settle()
	}
}

// click presses and releases the left button on one cell, settling after each.
func (h *usageHarness) click(x, y int) {
	h.update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.settle()
	h.update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.settle()
}

type usagePlaced struct{}

// resize gives the window width × height, keeping the browser beside a
// session or not.
func (h *usageHarness) resize(width, height int) {
	h.m.rail.state.Columns, h.m.rail.state.Rows = width, height
	h.place()
}

// besideSession puts the browser in the compositor's rail beside a session, or
// back over the whole window. Beside one, the list is compositor.RailColumns
// wide and the status and keys rows keep the window's width. The window must
// be at least compositor.SplitColumns wide.
func (h *usageHarness) besideSession(on bool) {
	h.beside = on
	h.place()
}

// usageSession stands in for the session beside the browser. A real one is a
// compositor visit, which reads tmux on every key, or a chat.
type usageSession struct{}

func (usageSession) tenantKey() shownKey { return shownKey{} }

// place lays out the window as readRail would from the compositor's state,
// then sends Update a message only the placement after it reads.
func (h *usageHarness) place() {
	m, s := h.m, &h.m.rail.state
	m.tenant, s.Live, s.Stage = nil, false, compositor.Stage{}
	m.width, m.height, m.touch = s.Columns, s.Rows, touch{}
	if h.beside {
		if s.Columns < compositor.SplitColumns {
			h.t.Fatalf("a %d-column window has no rail beside its session", s.Columns)
		}
		// compositor.conf: @skid_stage_left, _width, _caption, _rows, _top, _height.
		stage := compositor.Stage{Left: compositor.RailColumns + 1}
		stage.Width = s.Columns - stage.Left
		if s.Columns >= compositor.WideColumns {
			stage.Width -= compositor.SideColumns + 1
		}
		rows := s.Rows - compositor.FooterRows
		if s.Rows > compositor.FooterRows+terminal.MinimumRows+1 {
			rows--
		}
		if rows > terminal.MinimumRows {
			stage.Top = 1
		}
		stage.Height = rows - stage.Top
		m.tenant, s.Live, s.Stage, m.width = usageSession{}, true, stage, compositor.RailColumns
	}
	h.update(usagePlaced{})
	h.settle()
}

// plain repaints on the plain ground: no raise, faint for quiet.
func (h *usageHarness) plain() {
	h.m.ground = usageGround(false)
	h.view = h.m.View()
}

// frame is the last view as plain text, one string per row, padding kept.
func (h *usageHarness) frame() []string {
	return strings.Split(ansi.Strip(h.view.Content), "\n")
}

// styled is the painted frame with its style written inline: a styled run
// reads ⟦style|text⟧, style being the role unless ink, then bold, italic and
// raise (the ground's raise behind it), comma separated. Adjacent spans of one
// style merge. The pointer's hover underline and press fill are not drawn.
func (h *usageHarness) styled() []string {
	names := [...]string{"", "quiet", "muted", "gold", "ember", "moss", "frost", "bronze", "faint"}
	painted := h.m.paint()
	rows := make([]string, len(painted.lines))
	for y, l := range painted.lines {
		var b strings.Builder
		open := ""
		for _, part := range l {
			var marks []string
			if part.role != inkRole {
				marks = append(marks, names[part.role])
			}
			if part.bold {
				marks = append(marks, "bold")
			}
			if part.italic {
				marks = append(marks, "italic")
			}
			if part.background != nil && part.background == h.m.ground.raise {
				marks = append(marks, "raise")
			}
			if style := strings.Join(marks, ","); style != open {
				if open != "" {
					b.WriteString("⟧")
				}
				if style != "" {
					b.WriteString("⟦" + style + "|")
				}
				open = style
			}
			b.WriteString(part.text)
		}
		if open != "" {
			b.WriteString("⟧")
		}
		rows[y] = b.String()
	}
	return rows
}

// status and keys are those rows of the frame, trailing spaces trimmed; ""
// where the window has no such row.
func (h *usageHarness) status() string { return h.row(h.m.footer().status) }
func (h *usageHarness) keys() string   { return h.row(h.m.footer().hints) }

func (h *usageHarness) row(y int) string {
	frame := h.frame()
	if y < 0 || y >= len(frame) {
		return ""
	}
	return strings.TrimRight(frame[y], " ")
}

// hold parks every later request for route on machine until release. Routes:
// profiles, prepare, redeem, history, price, notifications.
func (h *usageHarness) hold(machine, route string) {
	h.fleet.mu.Lock()
	defer h.fleet.mu.Unlock()
	h.fleet.holds[[2]string{machine, route}] = true
}

// release ends the hold and answers its parked requests one at a time, in park
// order, from the world as it is now; each reply is delivered and settled
// before the next is answered.
func (h *usageHarness) release(machine, route string) {
	h.fleet.mu.Lock()
	delete(h.fleet.holds, [2]string{machine, route})
	h.fleet.mu.Unlock()
	released := false
	for i := 0; i < len(h.held); {
		held := h.held[i]
		if held.machine != machine || held.route != route {
			i++
			continue
		}
		h.held = slices.Delete(h.held, i, i+1)
		released = true
		close(held.release)
		msg, done := h.landed[held.command]
		delete(h.landed, held.command)
		if !done {
			msg, done = h.wait(held.command)
		}
		if done {
			h.deliver(msg)
			h.settle()
		}
	}
	if !released {
		h.t.Fatalf("nothing parked on %s %s", machine, route)
	}
}

// fail answers route on machine with status and an Unavailable error until
// fail is called again with status 0.
func (h *usageHarness) fail(machine, route string, status int) {
	h.fleet.mu.Lock()
	defer h.fleet.mu.Unlock()
	if status == 0 {
		delete(h.fleet.fails, [2]string{machine, route})
	} else {
		h.fleet.fails[[2]string{machine, route}] = status
	}
}

// change edits the world the fleet answers from.
func (h *usageHarness) change(edit func(world *usageWorld)) {
	h.fleet.mu.Lock()
	defer h.fleet.mu.Unlock()
	edit(&h.fleet.world)
}

// requests is every request the fleet received, in arrival order.
func (h *usageHarness) requests() []usageRequest {
	h.fleet.mu.Lock()
	defer h.fleet.mu.Unlock()
	return slices.Clone(h.fleet.requests)
}

// refusedExecs lists the process starts the browser's context refused, each
// as its call stack, innermost first.
func (h *usageHarness) refusedExecs() []string { return slices.Clone(h.execs) }

// advance moves the clock by d. Each tick due on the way is delivered at its
// own instant and settled before the clock moves on. A held request stops the
// clock, so none may be parked.
func (h *usageHarness) advance(d time.Duration) {
	end := time.Now().Add(d)
	for {
		if len(h.held) > 0 {
			h.t.Fatalf("release %s %s before the clock moves", h.held[0].machine, h.held[0].route)
		}
		timer := time.NewTimer(time.Until(end))
		select {
		case <-timer.C:
			synctest.Wait()
			for len(h.done) > 0 {
				h.fire(<-h.done)
			}
			return
		case done := <-h.done:
			timer.Stop()
			h.fire(done)
		}
	}
}

func (h *usageHarness) fire(done usageDone) {
	if !h.timers[done.command] {
		h.t.Fatalf("command %d answered while the clock moved", done.command)
	}
	delete(h.timers, done.command)
	h.deliver(done.msg)
	h.settle()
}

// usageSpend is one model's use on one machine on one day.
type usageSpend struct {
	daysAgo         int
	provider, model string
	tokens          int64
	cost            float64 // negative: no price
	reported        bool    // the provider reported the cost; else it is estimated
}

func addUsageTotals(t *api.UsageHistoryTotals, v api.UsageHistoryTotals) {
	t.Input, t.Output, t.CacheRead, t.CacheWrite = t.Input+v.Input, t.Output+v.Output, t.CacheRead+v.CacheRead, t.CacheWrite+v.CacheWrite
	t.Reasoning, t.Tokens, t.Sessions, t.Records = t.Reasoning+v.Reasoning, t.Tokens+v.Tokens, t.Sessions+v.Sessions, t.Records+v.Records
	t.Reported, t.Unpriced, t.PremiumUSD = t.Reported+v.Reported, t.Unpriced+v.Unpriced, t.PremiumUSD+v.PremiumUSD
	if v.CostUSD != nil {
		sum := *v.CostUSD
		if t.CostUSD != nil {
			sum += *t.CostUSD
		}
		t.CostUSD = &sum
	}
}

// usageHistoryPages is one machine's 1, 7, 30 and 90 day pages at usageNow,
// windowed as the gateway windows them in UTC.
func usageHistoryPages(accounts []api.UsageHistoryAccount, spends ...usageSpend) []api.UsageHistory {
	var pages []api.UsageHistory
	for _, days := range []int{1, 7, 30, 90} {
		page := api.UsageHistory{Days: days, TimeZone: "UTC", Accounts: accounts, Incomplete: []string{}, Models: []api.UsageHistoryRow{},
			Until: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), Periods: make([]api.UsageHistoryRow, days)}
		page.From = page.Until.AddDate(0, 0, -days)
		if days == 1 {
			// The day page is 24 hourly buckets ending at the current minute.
			page.Until, page.From, page.Periods = usageNow, usageNow.Add(-24*time.Hour), make([]api.UsageHistoryRow, 24)
		}
		for i := range page.Periods {
			page.Periods[i].Label = page.Until.AddDate(0, 0, -i-1).Format(time.DateOnly)
			if days == 1 {
				page.Periods[i].Label = page.Until.Add(-time.Duration(i+1) * time.Hour).Format("2006-01-02 15:04 -07:00")
			}
		}
		for _, s := range spends {
			if s.daysAgo >= days {
				continue
			}
			t := api.UsageHistoryTotals{Input: s.tokens / 10, Output: s.tokens / 20, CacheWrite: s.tokens / 20, Tokens: s.tokens,
				Records: int(s.tokens / 100_000), Sessions: max(1, int(s.tokens/50_000_000))}
			t.CacheRead, t.Reasoning = s.tokens-t.Input-t.Output-t.CacheWrite, t.Output/3
			switch {
			case s.cost < 0:
				t.Unpriced = t.Records
			case s.reported:
				t.CostUSD, t.Reported = new(s.cost), t.Records
			default:
				t.CostUSD = new(s.cost)
			}
			addUsageTotals(&page.Totals, t)
			addUsageTotals(&page.Periods[s.daysAgo].Totals, t)
			i := slices.IndexFunc(page.Models, func(r api.UsageHistoryRow) bool { return r.Provider == s.provider && r.Label == s.model })
			if i < 0 {
				i = len(page.Models)
				page.Models = append(page.Models, api.UsageHistoryRow{Provider: s.provider, Label: s.model})
			}
			addUsageTotals(&page.Models[i].Totals, t)
		}
		slices.SortFunc(page.Models, func(a, b api.UsageHistoryRow) int {
			return cmp.Or(cmp.Compare(b.Totals.Tokens, a.Totals.Tokens), cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Label, b.Label))
		})
		pages = append(pages, page)
	}
	return pages
}

// usageDefaultWorld is the made-up fleet of the approved frames
// (usage-page-scratch/frames/all.txt) at usageNow: macbook (this machine),
// dev-server (the hub) and desktop (personal's redeem machine), the seven
// accounts with their windows, personal's two banked grants, three machines'
// spend and one custom price on macbook.
func usageDefaultWorld() usageWorld {
	at := func(month time.Month, day, hour, minute int) *time.Time {
		return new(time.Date(2026, month, day, hour, minute, 0, 0, time.UTC))
	}
	ago := func(d time.Duration) time.Time { return usageNow.Add(-d) }
	window := func(used float64, resets *time.Time) *api.QuotaWindow {
		return &api.QuotaWindow{UsedPercent: used, ResetsAt: resets}
	}
	claude := func(used float64, resets *time.Time, fetched time.Time) api.ClaudeWindow {
		return api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: used, FetchedAt: fetched}, Reset: &api.ClaudeReset{ResetsAt: resets, FetchedAt: fetched}}
	}
	personal := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "personal", Provider: "Codex"}, State: api.QuotaReady,
		AccountLabel: "me@example.com", WorkspaceLabel: "Personal", Plan: "pro",
		FiveHour: window(38, at(12, 9, 17, 23)), SevenDay: window(81, at(12, 14, 19, 10)), WindowsAt: ago(2 * time.Minute),
		Meters: []api.QuotaMeter{{ID: "codex-spark", Label: "GPT-5.3-Codex-Spark", MeasuredAt: ago(2 * time.Minute), Windows: []api.QuotaMeterWindow{
			{DurationMinutes: 300, UsedPercent: 0, ResetsAt: at(12, 9, 20, 10)}, {DurationMinutes: 10080, UsedPercent: 4, ResetsAt: at(12, 15, 17, 10)}}}},
		BankedCount: new(2), CountAt: ago(3 * time.Minute), ExpiryKnown: true, NextExpiry: at(12, 30, 15, 10), ExpiryAt: ago(3 * time.Minute)}
	profiles := []api.QuotaProfileView{
		personal,
		{QuotaProfile: api.QuotaProfile{Key: "work", Provider: "Codex"}, State: api.QuotaReady,
			AccountLabel: "me@work.example", WorkspaceLabel: "Solid", Plan: "team",
			FiveHour: window(100, at(12, 9, 15, 51)), SevenDay: window(44, at(12, 11, 0, 10)), WindowsAt: ago(20 * time.Second)},
		{QuotaProfile: api.QuotaProfile{Key: "work2", Provider: "Codex"}, State: api.QuotaReady,
			AccountLabel: "me2@work.example", WorkspaceLabel: "Solid", Plan: "team",
			FiveHour: window(12, at(12, 9, 19, 12)), SevenDay: window(100, at(12, 12, 11, 10)), WindowsAt: ago(3 * time.Hour),
			BankedCount: new(1), CountAt: ago(3 * time.Hour)},
		{QuotaProfile: api.QuotaProfile{Key: "claude-work", Provider: "Claude"}, State: api.QuotaReady,
			AccountLabel: "me@work.example", WorkspaceLabel: "Solid", Plan: "max",
			ClaudeUsage: &api.QuotaClaudeView{SevenDay: claude(86, at(12, 12, 21, 10), ago(4*time.Minute)), FableSevenDay: claude(45, at(12, 12, 21, 10), ago(4*time.Minute))}},
		{QuotaProfile: api.QuotaProfile{Key: "claude-work2", Provider: "Claude"}, State: api.QuotaReady,
			AccountLabel: "me2@work.example", WorkspaceLabel: "Solid", Plan: "max",
			ClaudeUsage: &api.QuotaClaudeView{FiveHour: claude(55, at(12, 9, 17, 0), ago(2*time.Hour)),
				SevenDay: claude(21, at(12, 15, 16, 10), ago(2*time.Hour)), FableSevenDay: claude(9, at(12, 15, 16, 10), ago(2*time.Hour))}},
		{QuotaProfile: api.QuotaProfile{Key: "agy", Provider: "Antigravity"}, State: api.QuotaReady,
			AccountLabel: "me@example.com", Plan: "ultra",
			AntigravityUsage: &api.AntigravityUsage{SnapshotAt: ago(9 * time.Minute), Buckets: []api.AntigravityBucket{
				{ID: "claude-fable", RemainingFraction: new(0.20), ResetsAt: at(12, 10, 17, 10), ObservedAt: ago(9 * time.Minute)},
				{ID: "gemini-3-flash", RemainingFraction: new(0.99), ResetsAt: at(12, 9, 18, 10), ObservedAt: ago(9 * time.Minute)},
				{ID: "gemini-3-pro", RemainingFraction: new(0.62), ResetsAt: at(12, 9, 18, 10), ObservedAt: ago(9 * time.Minute)}}}},
		{QuotaProfile: api.QuotaProfile{Key: "spare", Provider: "Codex"}, State: api.QuotaUnavailable},
	}
	account := func(id, provider, label string) api.UsageHistoryAccount {
		return api.UsageHistoryAccount{ID: id, Provider: provider, Label: label}
	}
	return usageWorld{
		FleetID: "fleet-usage", Revision: 7,
		Machines: []fleet.Machine{{Machine: "macbook", Name: "macbook"}, {Machine: "dev-server", Name: "dev-server"}, {Machine: "desktop", Name: "desktop"}},
		Profiles: profiles,
		Preparations: map[string]api.QuotaPreparation{"personal": {View: personal, Route: &api.QuotaResetRoute{
			Machine: "desktop", AccountScope: "codex-personal", Seat: "seat-personal", Count: 2,
			Order: api.QuotaOrder{At: ago(3 * time.Minute), Detail: true, Origin: "desktop", Digest: "fixture-personal"},
			Grants: []api.QuotaGrant{
				{ID: "grant-weekly", Type: "weekly_limit_reset", Title: "weekly limit reset", Description: "resets your weekly usage now", ExpiresAt: at(12, 30, 15, 10)},
				{ID: "grant-five-hour", Type: "five_hour_limit_reset", Title: "5-hour limit reset", Description: "resets your 5-hour usage now",
					ExpiresAt: new(time.Date(2027, 1, 14, 9, 0, 0, 0, time.UTC))},
			}}}},
		History: map[string][]api.UsageHistory{
			"macbook": usageHistoryPages([]api.UsageHistoryAccount{account("codex-personal", "Codex", "personal"), account("claude-work", "Claude", "claude-work")},
				usageSpend{0, "Claude", "claude-fable-5-2", 561_000_000, 522, true},
				usageSpend{1, "Codex", "gpt-5.5-codex", 1_680_000_000, 1_566, false},
				usageSpend{6, "Claude", "claude-opus-5-5", 2_020_000_000, 2_328, true},
				usageSpend{12, "Codex", "gpt-5.3-codex-spark", 92_400_000, -1, false},
				usageSpend{40, "Claude", "claude-haiku-5-5", 56_300_000, 18.66, true}),
			"dev-server": usageHistoryPages([]api.UsageHistoryAccount{account("codex-work", "Codex", "work"), account("codex-work2", "Codex", "work2"), account("claude-work2", "Claude", "claude-work2")},
				usageSpend{0, "Codex", "gpt-5.5-codex", 841_000_000, 783, false},
				usageSpend{3, "Claude", "claude-fable-5-2", 2_240_000_000, 3_011, true},
				usageSpend{20, "Codex", "gpt-5.5-codex", 1_400_000_000, 1_305, false}),
			"desktop": usageHistoryPages([]api.UsageHistoryAccount{account("codex-personal", "Codex", "personal"), account("claude-work", "Claude", "claude-work")},
				usageSpend{2, "Codex", "gpt-5.5-codex", 2_520_000_000, 2_349, false},
				usageSpend{9, "Claude", "claude-opus-5-5", 561_000_000, 522, true}),
		},
		Prices: map[string]map[string]api.UsagePrice{"macbook": {"gpt-5.5-codex": {Input: new(1.25), Output: new(10.0)}}},
	}
}
