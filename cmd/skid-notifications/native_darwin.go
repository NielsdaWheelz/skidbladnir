//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework AppKit -framework UserNotifications -framework Foundation -framework CoreServices
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
)

type nativeEvent struct {
	Kind    string          `json:"kind"`
	Request uint64          `json:"request,omitempty"`
	OK      bool            `json:"ok,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
	Slot    string          `json:"slot,omitempty"`
	Episode int64           `json:"episode,omitempty"`
	Ref     string          `json:"ref,omitempty"`
}

type nativeBridge struct {
	mu       sync.Mutex
	next     uint64
	requests map[uint64]chan nativeEvent
	events   []nativeEvent
	wake     chan struct{}
	closed   bool
}

var bridge = nativeBridge{requests: make(map[uint64]chan nativeEvent), wake: make(chan struct{}, 1)}

// registerApplication admits one installed app to Launch Services. It does not start
// the notification runtime or request permission; installation owns this call.
func registerApplication(appPath string) error {
	path := C.CString(appPath)
	defer C.free(unsafe.Pointer(path))
	if status := C.skid_native_register(path); status != 0 {
		return fmt.Errorf("native app registration failed (%d)", status)
	}
	return nil
}

// stopApplication waits for the exact app to quit after its waiter stops.
// Its caller must remain on the original main thread while Cocoa advances.
func stopApplication(appPath string) error {
	path := C.CString(appPath)
	defer C.free(unsafe.Pointer(path))
	if C.skid_native_stop_application(path) != 0 {
		return errors.New("notification app did not stop")
	}
	return nil
}

//export goSkidNativeEvent
func goSkidNativeEvent(encoded *C.char) {
	var event nativeEvent
	if json.Unmarshal([]byte(C.GoString(encoded)), &event) != nil {
		return
	}
	if event.Request != 0 {
		bridge.mu.Lock()
		response := bridge.requests[event.Request]
		delete(bridge.requests, event.Request)
		bridge.mu.Unlock()
		if response != nil {
			response <- event
		}
		return
	}
	// Native callbacks only append under the bridge's lock. One app-owned
	// consumer drains them; no callback starts a detached background task.
	bridge.mu.Lock()
	if !bridge.closed {
		bridge.events = append(bridge.events, event)
		select {
		case bridge.wake <- struct{}{}:
		default:
		}
	}
	bridge.mu.Unlock()
}

func (native *nativeBridge) drain() []nativeEvent {
	native.mu.Lock()
	defer native.mu.Unlock()
	events := native.events
	native.events = nil
	return events
}

func (native *nativeBridge) close() {
	native.mu.Lock()
	defer native.mu.Unlock()
	native.closed = true
	native.events = nil
}

// call sends one operation to the native side and waits for its reply. Post
// runs on the calling thread; every other operation dispatches to main.
func (native *nativeBridge) call(ctx context.Context, operation string, value, result any) error {
	encoded, _ := json.Marshal(value)
	native.mu.Lock()
	native.next++
	id := native.next
	response := make(chan nativeEvent, 1)
	native.requests[id] = response
	native.mu.Unlock()
	op, payload := C.CString(operation), C.CString(string(encoded))
	C.skid_native_send(C.uint64_t(id), op, payload)
	C.free(unsafe.Pointer(op))
	C.free(unsafe.Pointer(payload))
	select {
	case <-ctx.Done():
		native.mu.Lock()
		delete(native.requests, id)
		native.mu.Unlock()
		return ctx.Err()
	case event := <-response:
		if !event.OK {
			fmt.Fprintf(os.Stderr, "notification native %s unavailable\n", operation)
			return errors.New("native notification operation unavailable")
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(event.Value, result)
	}
}

func nativeLoop(name string) error {
	port := C.CString(name)
	defer C.free(unsafe.Pointer(port))
	if C.skid_native_run(port) == 0 {
		return attention.ErrUnavailable
	}
	return nil
}

func nativeStop() { C.skid_native_stop() }
