package terminalclient

import (
	"bytes"
	"fmt"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
)

type stageMode uint8

const (
	closePrefix compositor.NavKey = 255
	closeSuffix compositor.NavKey = 254
)
const closeChordTimeout = 300 * time.Millisecond

const (
	stageWork stageMode = iota
	stageNavigate
)

type sentStroke struct {
	sequence uint64
	token    inputToken
}

// stageNavigation holds the unread part of the current tty read while a
// decision is pending. Guest output does not wait for a keyboard decision.
type stageNavigation struct {
	wire                      *compositor.NavWire
	mode                      stageMode
	lifetime                  uint64
	sequence                  uint64
	pending                   *sentStroke
	tail                      []byte
	held                      map[string][]byte
	closePrefix, closeRelease []byte
	closeBy                   time.Time
}

func (s *stageNavigation) request(key compositor.NavKey, token inputToken) error {
	if key == compositor.NavBegin || key == compositor.NavClose && s.mode == stageWork {
		s.lifetime++
		s.sequence = 0
	} else if key != compositor.NavReady {
		s.sequence++
	}
	s.pending = &sentStroke{s.sequence, token}
	return s.wire.Send(compositor.NavStroke{Lifetime: s.lifetime, Stroke: s.sequence, Key: key})
}

func (s *stageNavigation) ignored() error {
	return s.wire.Send(compositor.NavStroke{Lifetime: s.lifetime, Key: compositor.NavIgnored})
}

func (s *stageNavigation) paired(token inputToken, send bool) bool {
	id, release := reportedRelease(token)
	if id == "" {
		return send || token.kind == mouseRelease && s.mode == stageWork
	}
	if token.kind == keyRelease || token.kind == mouseRelease {
		_, held := s.held[id]
		delete(s.held, id)
		return held
	}
	if send && (token.kind == keyPress || token.kind == mousePress) {
		if s.held == nil {
			s.held = make(map[string][]byte)
		}
		s.held[id] = release
	}
	return send
}

func (s *stageNavigation) releaseHeld() []byte {
	var data []byte
	for _, release := range s.held {
		data = append(data, release...)
	}
	clear(s.held)
	return data
}

// Explicit event parameters identify keys whose protocol reports releases.
// SGR button releases use the same button and the latest paired coordinates.
func reportedRelease(token inputToken) (id string, release []byte) {
	wire := token.wire
	if len(wire) < 4 || wire[0] != '\x1b' || wire[1] != '[' {
		return "", nil
	}
	switch wire[len(wire)-1] {
	case 'u':
		code, params, ok := bytes.Cut(wire[2:len(wire)-1], []byte(";"))
		mods, _, _ := bytes.Cut(params, []byte(";"))
		mod, _, reports := bytes.Cut(mods, []byte(":"))
		if !ok || !reports {
			return "", nil
		}
		point, _, _ := bytes.Cut(code, []byte(":"))
		return "k" + string(point), fmt.Appendf(nil, "\x1b[%s;%s:3u", code, mod)
	case 'M', 'm':
		if wire[2] == '<' && (token.kind == mousePress || token.kind == mouseRelease) {
			button, _, _ := bytes.Cut(wire[3:len(wire)-1], []byte(";"))
			b, _ := strconv.Atoi(string(button))
			return "m" + strconv.Itoa(b&0xc3), append(bytes.Clone(wire[:len(wire)-1]), 'm')
		}
	}
	return "", nil
}

func (s *stageNavigation) flushClose(out []byte) []byte {
	if len(s.closePrefix) != 0 && len(s.closeRelease) == 0 {
		s.paired(inputToken{kind: keyPress, key: closePrefix, wire: s.closePrefix}, true)
	}
	out = append(append(out, s.closePrefix...), s.closeRelease...)
	s.closePrefix, s.closeRelease, s.closeBy = nil, nil, time.Time{}
	return out
}

func (s *stageNavigation) read(keys *visitKeys, data []byte, expired bool, forward func([]byte) error) (bool, error) {
	var out []byte
	var detach bool
	var err error
	now := time.Now()
	if !s.closeBy.IsZero() && !now.Before(s.closeBy) {
		out = s.flushClose(out)
	}
	accept := func(token inputToken) bool {
		var command compositor.NavKey
		switch s.mode {
		case stageWork:
			if len(s.closePrefix) != 0 {
				switch {
				case token.key == closePrefix && token.kind == keyRelease:
					s.closeRelease = bytes.Clone(token.wire)
					return false
				case token.key == closePrefix && token.kind == keyRepeat:
					return false
				case token.kind == terminalData:
					out = append(out, token.wire...)
					return false
				case token.key == closeSuffix && token.kind == keyPress:
					s.closePrefix, s.closeRelease, s.closeBy = nil, nil, time.Time{}
					if s.wire == nil {
						err = ErrCloseRequested
						return true
					}
					command = compositor.NavClose
				default:
					out = s.flushClose(out)
				}
			}
			if command != 0 {
				break
			}
			if token.kind == keyPress && token.key == closePrefix && len(keys.prefix) == 0 {
				s.closePrefix, s.closeBy = bytes.Clone(token.wire), now.Add(closeChordTimeout)
				return false
			}
			if s.wire != nil && token.kind == keyPress && token.key == escapePrefix && len(keys.prefix) == 0 {
				command = compositor.NavBegin
			} else if token.kind == keyRelease || token.kind == mouseRelease {
				if s.paired(token, false) || len(keys.prefix) != 0 && token.key == escapePrefix {
					out, detach = keys.accept(out, token)
				}
			} else {
				old := len(out)
				out, detach = keys.accept(out, token)
				if len(out) != old {
					s.paired(token, true)
				}
			}
		case stageNavigate:
			if token.key == closeSuffix || token.key == closePrefix {
				token.key = otherKey
			}
			switch token.kind {
			case keyRelease, mouseRelease:
				if s.paired(token, false) {
					out = append(out, token.wire...)
				}
			case terminalData:
				out = append(out, token.wire...)
			case focusOut:
				out = append(out, token.wire...)
				command = compositor.NavBlur
			case keyPress, mousePress, bracketedPaste:
				command = token.key
			}
		}
		if command == 0 {
			return detach
		}
		err = forward(out)
		out = nil
		if err == nil {
			err = s.request(command, token)
		}
		return err != nil || s.pending != nil
	}
	if expired {
		if !keys.deadline.IsZero() && !now.Before(keys.deadline) {
			accept(keys.expired())
		}
	} else {
		s.tail = keys.scan(data, now, accept)
	}
	if send := forward(out); send != nil {
		err = send
	}
	return detach, err
}

func (s *stageNavigation) decide(keys *visitKeys, decision compositor.NavDecision, forward func([]byte) error) (bool, error) {
	if decision.Lifetime != s.lifetime || s.mode == stageWork && s.pending == nil {
		return false, nil
	}
	pending := s.pending
	if decision.Final {
		if decision.Verdict != compositor.NavResume && decision.Verdict != compositor.NavYield {
			return false, nil
		}
	} else if pending == nil || pending.sequence != decision.Stroke {
		return false, nil
	}
	s.pending = nil
	switch decision.Verdict {
	case compositor.NavPrefix:
		keys.prefix = bytes.Clone(pending.token.wire)
		keys.suppressUp = false
	case compositor.NavStay:
		s.mode = stageNavigate
	case compositor.NavResume, compositor.NavLiteral:
		s.mode = stageWork
		if !decision.Final && (decision.Verdict == compositor.NavLiteral || pending.token.kind == mousePress) {
			s.paired(pending.token, true)
			if err := forward(pending.token.wire); err != nil {
				return false, err
			}
		}
	case compositor.NavYield, compositor.NavDetach:
		if err := forward(s.releaseHeld()); err != nil {
			return true, err
		}
		if decision.Verdict == compositor.NavYield {
			var ignored bool
			keys.scan(s.tail, time.Now(), func(token inputToken) bool {
				ignored = token.kind == keyPress || token.kind == bracketedPaste || token.kind == mousePress
				return ignored
			})
			if ignored {
				if err := s.ignored(); err != nil {
					return true, err
				}
			}
			return true, s.wire.Send(compositor.NavStroke{Lifetime: s.lifetime, Key: compositor.NavRetired})
		}
		return true, nil
	}
	tail := s.tail
	s.tail = nil
	if len(tail) != 0 {
		return s.read(keys, tail, false, forward)
	}
	return false, nil
}
