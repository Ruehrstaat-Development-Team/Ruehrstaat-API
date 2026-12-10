// Package live tells pages to look again: a page subscribes to a key (an operation, a
// timetable, the departures board) and every write that may change what it shows notifies
// that key after it is committed. With Redis the notices go through a pub/sub channel, so
// every API instance hears them; without, they stay in this process.
package live

import (
	"context"
	"sync"
	"sync/atomic"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/logging"

	"github.com/google/uuid"
)

var log = logging.Logger{Package: "services/live"}

// The channel kept the name it had when only logistics used it, so instances of both versions
// hear each other during a deploy.
const changedChannel = "logistics:changed"

type hub struct {
	mu   sync.Mutex
	subs map[uuid.UUID]map[chan struct{}]struct{}
}

var subscribers = &hub{subs: map[uuid.UUID]map[chan struct{}]struct{}{}}

// bridged is set while this process listens on the Redis channel.
var bridged atomic.Bool

var (
	closing   = make(chan struct{})
	closeOnce sync.Once
)

// Bridged reports whether notices go through Redis.
func Bridged() bool { return bridged.Load() }

// Closing is closed when the server shuts down, so open streams end instead of holding the
// shutdown up.
func Closing() <-chan struct{} { return closing }

// Close ends every open stream.
func Close() { closeOnce.Do(func() { close(closing) }) }

// Subscribe returns a channel that receives a value whenever what key names may have changed,
// and a function to stop. Signals don't queue: one pending signal means "look again".
func Subscribe(key uuid.UUID) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	subscribers.mu.Lock()
	if subscribers.subs[key] == nil {
		subscribers.subs[key] = map[chan struct{}]struct{}{}
	}
	subscribers.subs[key][ch] = struct{}{}
	subscribers.mu.Unlock()
	return ch, func() {
		subscribers.mu.Lock()
		delete(subscribers.subs[key], ch)
		if len(subscribers.subs[key]) == 0 {
			delete(subscribers.subs, key)
		}
		subscribers.mu.Unlock()
	}
}

func deliver(key uuid.UUID) {
	subscribers.mu.Lock()
	defer subscribers.mu.Unlock()
	for ch := range subscribers.subs[key] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// StartBridge listens on the Redis channel until ctx ends. Without Redis notices stay local.
func StartBridge(ctx context.Context) {
	if cache.Redis == nil {
		return
	}
	sub := cache.Redis.Subscribe(ctx, changedChannel)
	if _, err := sub.Receive(ctx); err != nil {
		log.Println("live updates stay in this process:", err)
		_ = sub.Close()
		return
	}
	bridged.Store(true)
	go func() {
		<-ctx.Done()
		_ = sub.Close()
	}()
	go func() {
		defer bridged.Store(false)
		for msg := range sub.Channel() {
			if id, err := uuid.Parse(msg.Payload); err == nil {
				deliver(id)
			}
		}
	}()
}

// Notify tells everyone watching these keys to look again.
func Notify(ctx context.Context, keys ...uuid.UUID) {
	for _, id := range keys {
		if bridged.Load() {
			if err := cache.Redis.Publish(ctx, changedChannel, id.String()).Err(); err == nil {
				continue
			}
		}
		deliver(id)
	}
}
