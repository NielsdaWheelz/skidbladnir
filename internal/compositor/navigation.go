package compositor

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"time"
)

// NavKey is a press the desktop can interpret without seeing guest input.
type NavKey uint8

const (
	NavBegin NavKey = iota + 1
	NavLost
	NavReady
	NavIgnored
	NavRetired
	NavTab
	NavBackTab
	NavUp
	NavDown
	NavLeft
	NavRight
	NavEnter
	NavEscape
	NavPrefixKey
	NavDetachKey
	NavOther
	NavBlur
	NavWorkClick
	NavClose
	NavCloseKey
	NavParked
	NavParkUncertain
	NavParkEarlyConfirm
	NavFreshKey
	NavCloneKey
)

type NavVerdict uint8

const (
	NavPrefix NavVerdict = iota + 1
	NavStay
	NavResume
	NavLiteral
	NavYield
	NavDetach
	NavParkClose
	NavParkDraft
)

type NavAnchor struct {
	Visit    string
	Lifetime uint64
}

type NavStroke struct {
	Lifetime uint64
	Stroke   uint64
	Key      NavKey
}

type NavDecision struct {
	Lifetime uint64
	Stroke   uint64
	Verdict  NavVerdict
	Final    bool
}

// NavEvent carries the exact connection that produced a stroke. An unsolicited
// verdict uses the begin event, including its lifetime, even when a key waits.
type NavEvent struct {
	Anchor NavAnchor
	Stroke uint64
	Key    NavKey
	wire   *NavWire
}

func (e NavEvent) SameWire(other NavEvent) bool { return e.wire == other.wire }

func (e NavEvent) Reply(verdict NavVerdict) error {
	return e.wire.write(NavDecision{Lifetime: e.Anchor.Lifetime, Stroke: e.Stroke, Verdict: verdict})
}

func (e NavEvent) End(verdict NavVerdict) error {
	return e.wire.write(NavDecision{Lifetime: e.Anchor.Lifetime, Verdict: verdict, Final: true})
}

// NavWire is private to one browser and one mounted stage. There is one writer
// and one reader on each side. The browser event loop writes all its verdicts.
type NavWire struct {
	conn net.Conn
	in   *json.Decoder
	out  *json.Encoder
}

func navWire(conn net.Conn) *NavWire {
	return &NavWire{conn: conn, in: json.NewDecoder(conn), out: json.NewEncoder(conn)}
}

func (w *NavWire) Close() error { return w.conn.Close() }

func (w *NavWire) write(message any) (err error) {
	defer func() {
		if err != nil {
			_ = w.Close()
		}
	}()
	if err := w.conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		return err
	}
	return w.out.Encode(message)
}

func (w *NavWire) Send(stroke NavStroke) error { return w.write(stroke) }

func (w *NavWire) Receive() (NavDecision, error) {
	var decision NavDecision
	err := w.in.Decode(&decision)
	return decision, err
}

func ConnectNavigation(ctx context.Context, directory, visit string) (*NavWire, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(directory, "keys"))
	if err != nil {
		return nil, err
	}
	wire := navWire(conn)
	if err := wire.write(visit); err != nil {
		wire.Close()
		return nil, err
	}
	return wire, nil
}

func (client *Client) NavigationEvents() <-chan NavEvent { return client.navEvents }

func (client *Client) listenNavigation() error {
	listener, err := net.Listen("unix", filepath.Join(client.directory, "keys"))
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	client.stopNav = func() { stop(); _ = listener.Close() }
	client.navEvents = make(chan NavEvent)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go client.readNavigation(ctx, navWire(conn))
		}
	}()
	return nil
}

func (client *Client) readNavigation(ctx context.Context, wire *NavWire) {
	defer wire.Close()
	stop := context.AfterFunc(ctx, func() { _ = wire.Close() })
	defer stop()
	var visit string
	if wire.in.Decode(&visit) != nil {
		return
	}
	var stroke NavStroke
	for {
		if wire.in.Decode(&stroke) != nil {
			stroke.Key = NavLost
		}
		select {
		case client.navEvents <- NavEvent{Anchor: NavAnchor{Visit: visit, Lifetime: stroke.Lifetime}, Stroke: stroke.Stroke, Key: stroke.Key, wire: wire}:
		case <-ctx.Done():
			return
		}
		if stroke.Key == NavLost {
			return
		}
	}
}
