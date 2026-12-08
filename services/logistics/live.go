package logistics

import (
	"context"
	"sync"
	"sync/atomic"

	"ruehrstaat-backend/cache"
	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/logging"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Live updates: pages watching an operation subscribe here, and every write that can change
// an operation's numbers notifies after it is committed. With Redis the notices go through a
// pub/sub channel, so every API instance hears them; without, they stay in this process.

var log = logging.Logger{Package: "services/logistics"}

const changedChannel = "logistics:changed"

type hub struct {
	mu   sync.Mutex
	subs map[uuid.UUID]map[chan struct{}]struct{}
}

var live = &hub{subs: map[uuid.UUID]map[chan struct{}]struct{}{}}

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

// Subscribe returns a channel that receives a value whenever the operation may have changed,
// and a function to stop. Signals don't queue: one pending signal means "look again".
func Subscribe(operation uuid.UUID) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	live.mu.Lock()
	if live.subs[operation] == nil {
		live.subs[operation] = map[chan struct{}]struct{}{}
	}
	live.subs[operation][ch] = struct{}{}
	live.mu.Unlock()
	return ch, func() {
		live.mu.Lock()
		delete(live.subs[operation], ch)
		if len(live.subs[operation]) == 0 {
			delete(live.subs, operation)
		}
		live.mu.Unlock()
	}
}

func deliver(operation uuid.UUID) {
	live.mu.Lock()
	defer live.mu.Unlock()
	for ch := range live.subs[operation] {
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

// Notify tells everyone watching these operations to look again.
func Notify(ctx context.Context, operations ...uuid.UUID) {
	for _, id := range operations {
		if bridged.Load() {
			if err := cache.Redis.Publish(ctx, changedChannel, id.String()).Err(); err == nil {
				continue
			}
		}
		deliver(id)
	}
}

// NotifySite notifies the operations linked to a construction site.
func NotifySite(ctx context.Context, tx *gorm.DB, marketID int64) {
	notifyWhere(ctx, tx.Model(&entities.LogisticsOperation{}).Where("site_market_id = ?", marketID), "id")
}

// NotifyCarrier notifies the operations a carrier is in: its cargo, place, orders or space
// changed.
func NotifyCarrier(ctx context.Context, tx *gorm.DB, carrierID uuid.UUID) {
	notifyWhere(ctx, tx.Model(&entities.OperationCarrier{}).Where("carrier_id = ?", carrierID), "operation_id")
}

// NotifyUser notifies the operations a commander takes part in.
func NotifyUser(ctx context.Context, tx *gorm.DB, userID uuid.UUID) {
	notifyWhere(ctx, tx.Model(&entities.OperationParticipant{}).Where("user_id = ?", userID), "operation_id")
}

func notifyWhere(ctx context.Context, query *gorm.DB, column string) {
	var ids []uuid.UUID
	if err := query.WithContext(ctx).Pluck(column, &ids).Error; err != nil {
		log.Println("find operations to notify:", err)
		return
	}
	Notify(ctx, ids...)
}
