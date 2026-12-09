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
	stageWork stageMode = iota
	stagePrefix
	stageNavigate
)

type sentStroke struct {
	sequence uint64
	token    inputToken
}

// stageNavigation holds the unread part of the current tty read while a
// decision is pending. Guest output does not wait for a keyboard decision.
type stageNavigation struct {
	wire     *compositor.NavWire
	mode     stageMode
	lifetime uint64
	sequence uint64
	pending  *sentStroke
	tail     []byte
	held     map[string][]byte
	park     func([]byte, bool) (compositor.NavKey, bool, error)
}

func (s *stageNavigation) request(key compositor.NavKey, token inputToken) error {
	if key == compositor.NavBegin {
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
		return send || token.kind == mouseRelease && s.mode != stageNavigate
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

func (s *stageNavigation) read(keys *visitKeys, data []byte, expired bool, forward func([]byte) error) (bool, error) {
	var out []byte
	var detach bool
	var err error
	accept := func(token inputToken) bool {
		var command compositor.NavKey
		send := s.mode != stageNavigate
		switch token.kind {
		case terminalData, focusIn:
			send = true
		case keyRelease, mouseRelease:
			send = false // paired below, regardless of where focus moved
		case keyRepeat:
			if id, _ := reportedRelease(token); id != "" {
				_, held := s.held[id]
				send = s.mode == stageWork && held
			}
		case focusOut:
			send = true
			if s.mode == stagePrefix {
				s.mode = stageWork
			}
			if s.mode == stageNavigate {
				command = compositor.NavBlur
			}
		default:
			switch {
			case s.mode == stageNavigate:
				switch token.kind {
				case mouseMotion:
					command = compositor.NavOther
				case keyPress, mousePress, bracketedPaste:
					command = token.key
				}
			case s.mode == stagePrefix:
				s.mode = stageWork
				if token.kind == keyPress {
					send = false
					switch token.key {
					case detachSuffix:
						detach = true
					case compositor.NavCloseKey:
						if s.wire == nil {
							err = ErrCloseRequested
						} else {
							command = compositor.NavClose
						}
					case compositor.NavFreshKey, compositor.NavCloneKey:
						if s.wire == nil {
							err = DraftRequested{Clone: token.key == compositor.NavCloneKey}
						} else {
							command = token.key
						}
					case escapePrefix:
						send = true
					}
				}
			case token.kind == keyPress && token.key == escapePrefix:
				send = false
				if s.wire == nil {
					s.mode = stagePrefix
				} else {
					command = compositor.NavBegin
				}
			}
		}
		if s.paired(token, send) {
			out = append(out, token.wire...)
		} else if token.key == compositor.NavEscape && keys.pasteStartMatch == 1 {
			keys.suppressedEscape = true
		}
		if command != 0 {
			if err = forward(out); err == nil {
				err = s.request(command, token)
			}
			out = nil
		}
		return detach || err != nil || s.pending != nil
	}
	if expired {
		accept(keys.expired())
	} else {
		s.tail = keys.scan(data, time.Now(), accept)
	}
	if send := forward(out); send != nil {
		err = send
	}
	return detach, err
}

func (s *stageNavigation) parkStroke(stroke *sentStroke, acknowledge bool) error {
	closeReview := stroke.token.key == compositor.NavCloseKey
	key, ignored, err := s.park(s.tail, closeReview)
	s.tail = nil
	if err != nil {
		return err
	}
	ack := compositor.NavStroke{Lifetime: s.lifetime, Stroke: stroke.sequence, Key: key}
	if ignored && !closeReview {
		notice := ack
		notice.Key = compositor.NavIgnored
		if err := s.wire.Send(notice); err != nil {
			return err
		}
	}
	if acknowledge {
		return s.wire.Send(ack)
	}
	return nil
}

func (s *stageNavigation) decide(keys *visitKeys, decision compositor.NavDecision, forward func([]byte) error) (bool, error) {
	if decision.Lifetime != s.lifetime || s.mode != stageNavigate && s.pending == nil {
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
		s.mode = stagePrefix
	case compositor.NavStay:
		s.mode = stageNavigate
	case compositor.NavResume, compositor.NavLiteral:
		s.mode = stageWork
		if decision.Verdict == compositor.NavResume && pending != nil {
			// A refused modal request still owns the remainder of its read.
			switch pending.token.key {
			case compositor.NavCloseKey, compositor.NavFreshKey, compositor.NavCloneKey:
				return false, s.parkStroke(pending, false)
			}
		}
		if !decision.Final && (decision.Verdict == compositor.NavLiteral || pending.token.kind == mousePress) {
			s.paired(pending.token, true)
			if err := forward(pending.token.wire); err != nil {
				return false, err
			}
		}
	case compositor.NavParkClose, compositor.NavParkDraft:
		if pending == nil {
			return false, nil
		}
		key := pending.token.key
		if decision.Verdict == compositor.NavParkClose && key != compositor.NavCloseKey ||
			decision.Verdict == compositor.NavParkDraft && key != compositor.NavFreshKey && key != compositor.NavCloneKey {
			return false, nil
		}
		s.mode = stageWork
		if err := forward(s.releaseHeld()); err != nil {
			return false, err
		}
		return false, s.parkStroke(pending, true)
	case compositor.NavYield, compositor.NavDetach:
		if err := forward(s.releaseHeld()); err != nil {
			return true, err
		}
		if decision.Verdict == compositor.NavYield {
			var ignored bool
			keys.scan(s.tail, time.Now(), func(token inputToken) bool {
				ignored = token.typeahead()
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
