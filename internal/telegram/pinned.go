package telegram

import (
	"context"
	"errors"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const (
	// pinEvery is the least time between two edits of the pinned status, and
	// pinAges how long ages alone may grow old in it.
	pinEvery = time.Minute
	pinAges  = 5 * time.Minute
)

// pinStatus keeps one status message pinned and current while on, and unpins
// it when not. The message itself says when it was last updated.
func (l *Loop) pinStatus(ctx context.Context, p control.PinnedStatus, on bool, now time.Time) error {
	if p.Chat != l.Chat { // paired with another chat since
		p = control.PinnedStatus{Chat: l.Chat}
	}
	switch {
	case !on && p.Message == 0:
		return nil
	case !on:
		return l.unpin(ctx, p)
	case p.Message != 0 && !p.Pinned:
		// The last pass sent it and could not pin it.
		if err := l.pin(ctx, &p); err != nil {
			return err
		}
	}
	since := now.Sub(p.At)
	if since < pinEvery && since >= 0 {
		return nil
	}
	r, err := l.readStatus()
	if err != nil {
		return err
	}
	if p.Message != 0 && l.awaitsHosts(r.StatusReport, now) {
		return nil // it keeps the slots it shows
	}
	content, shown := statusText(r, l.Dashboard, "", false), statusText(r, l.Dashboard, "", true)
	if p.Message != 0 && content == p.Content && (shown == p.Shown || since < pinAges && since >= 0) {
		return nil
	}
	text := statusText(r, l.Dashboard, "updated "+r.At.In(now.Location()).Format("2 Jan 15:04"), true)
	// Kept before the call: one that fails, or whose outcome is unknown, is
	// tried again no sooner than an edit would be.
	p.At = now
	if err := l.savePinned(ctx, p); err != nil {
		return err
	}
	keys := keyboard{Rows: append([][]button{{{Text: "Queue", Data: tapPinnedQueue}}}, dashboardRow(page(l.Dashboard, "now"))...)}
	if p.Message != 0 {
		_, err := l.show(ctx, p.Message, text, keys)
		var refused *apiError
		if !errors.As(err, &refused) || !refused.Gone {
			if err != nil {
				return err
			}
			p.Content, p.Shown = content, shown
			return l.savePinned(ctx, p)
		}
		p.Message = 0
	}
	message, err := l.show(ctx, 0, text, keys)
	if err != nil {
		return errors.Join(err, l.savePinned(ctx, p))
	}
	p.Message, p.Pinned, p.Content, p.Shown = message, false, content, shown
	if err := l.savePinned(ctx, p); err != nil {
		return err
	}
	return l.pin(ctx, &p)
}

// pin pins p's message without a sound. A refusal for good leaves it
// unpinned, still kept current.
func (l *Loop) pin(ctx context.Context, p *control.PinnedStatus) error {
	err := l.Bot.call(ctx, "pinChatMessage", map[string]any{"chat_id": l.Chat, "message_id": p.Message, "disable_notification": true}, nil)
	if err != nil && !refusedForGood(err) {
		return err
	}
	l.log(err)
	p.Pinned = true
	return l.savePinned(ctx, *p)
}

// unpin unpins p's message, which stays in the chat, and forgets it.
func (l *Loop) unpin(ctx context.Context, p control.PinnedStatus) error {
	err := l.Bot.call(ctx, "unpinChatMessage", map[string]any{"chat_id": l.Chat, "message_id": p.Message}, nil)
	if err != nil && !refusedForGood(err) {
		return err
	}
	l.log(err)
	return l.savePinned(ctx, control.PinnedStatus{Chat: l.Chat, At: p.At})
}

// refusedForGood is whether Telegram refused a request that it would refuse
// again, as for a message that is gone.
func refusedForGood(err error) bool {
	var refused *apiError
	return errors.As(err, &refused) && refused.Code == 400
}

func (l *Loop) savePinned(ctx context.Context, p control.PinnedStatus) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SavePinnedStatus(p)
		return nil
	})
}
