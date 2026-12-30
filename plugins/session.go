package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/CorrectRoadH/Files/plugins/sdk"
)

const sessionTTL = 15 * time.Minute

type SessionScope struct {
	User, Plugin, Revision string
}

type sessionPicker struct {
	target string
	spec   sdk.PickPathSpec
}

type Session struct {
	owner *Sessions
	id    string
}

type sessionState struct {
	scope   SessionScope
	expires time.Time
	values  map[string]json.RawMessage
	pickers map[string]sessionPicker
	order   []string
}

// Sessions keeps short-lived interactive state on the host.
type Sessions struct {
	mu     sync.Mutex
	states map[string]*sessionState
}

func newOpaqueToken() string {
	var random [32]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func (s *Sessions) Open(scope SessionScope, id string, now time.Time) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		state := s.states[id]
		if state == nil || state.scope != scope || !now.Before(state.expires) {
			return Session{}, ErrStale
		}
		state.expires = now.Add(sessionTTL)
		return Session{s, id}, nil
	}
	s.expire(now)
	if len(s.states) >= 2048 {
		return Session{}, ErrQuota
	}
	if s.states == nil {
		s.states = make(map[string]*sessionState)
	}
	id = newOpaqueToken()
	s.states[id] = &sessionState{scope: scope, expires: now.Add(sessionTTL), values: make(map[string]json.RawMessage)}
	return Session{s, id}, nil
}

func (s *Sessions) Close(scope SessionScope, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state := s.states[id]; state != nil && state.scope == scope {
		delete(s.states, id)
	}
}

func (s *Sessions) Revoke(user, plugin string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, state := range s.states {
		if state.scope.User == user && state.scope.Plugin == plugin {
			delete(s.states, id)
		}
	}
}

func (s *Sessions) expire(now time.Time) {
	for id, state := range s.states {
		if !now.Before(state.expires) {
			delete(s.states, id)
		}
	}
}

func (s *Sessions) Expire(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expire(now)
}

func (s Session) ID() string { return s.id }

func (s Session) Call(ctx context.Context, method string, args []json.RawMessage) (any, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	state := s.owner.states[s.id]
	if state == nil || !time.Now().Before(state.expires) {
		return nil, ErrStale
	}
	if method == "session.clear" && len(args) == 0 {
		clear(state.values)
		return true, nil
	}
	var key string
	if !decodeArg(args, 0, &key) || !Segment(key) {
		return nil, ErrInvalid
	}
	switch method {
	case "session.get":
		if len(args) == 1 {
			return state.values[key], nil
		}
	case "session.delete":
		if len(args) == 1 {
			_, ok := state.values[key]
			delete(state.values, key)
			return ok, nil
		}
	case "session.set":
		if len(args) == 2 && len(args[1]) <= 16<<10 && json.Valid(args[1]) {
			if _, ok := state.values[key]; !ok && len(state.values) >= 32 {
				return false, nil
			}
			state.values[key] = args[1]
			return true, nil
		}
	}
	return nil, ErrInvalid
}

func (s Session) AddPicker(target string, spec sdk.PickPathSpec) (string, error) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	state := s.owner.states[s.id]
	if state == nil || !time.Now().Before(state.expires) {
		return "", ErrStale
	}
	if state.pickers == nil {
		state.pickers = make(map[string]sessionPicker)
	}
	if len(state.order) >= 32 {
		delete(state.pickers, state.order[0])
		state.order = state.order[1:]
	}
	id := newOpaqueToken()
	state.pickers[id] = sessionPicker{target, spec}
	state.order = append(state.order, id)
	return id, nil
}

func (s Session) Picker(id, target string) (sdk.PickPathSpec, error) {
	s.owner.mu.Lock()
	defer s.owner.mu.Unlock()
	if state := s.owner.states[s.id]; state != nil && time.Now().Before(state.expires) {
		if picker, ok := state.pickers[id]; ok && picker.target == target {
			return picker.spec, nil
		}
	}
	return sdk.PickPathSpec{}, ErrDenied
}
