package main

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/dock"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// attention is the shell's half of "a turn finished or asked a question while
// you were away": a native notification (at:notify) and the dock badge
// (at:badge: the unseen count, or a dot while agents are working). The UI decides when; the shell only knows how. Both services
// start lazily on first use, and a platform or build that cannot host them
// (an unbundled macOS binary has no bundle id for notifications) turns that
// half into a no-op instead of failing the app.
type attention struct {
	app *application.App

	notifyOnce sync.Once
	notifier   *notifications.NotificationService
	// categories is set when the notification categories below registered
	// successfully; otherwise notifications go out without actions.
	categories bool

	badgeOnce sync.Once
	badger    *dock.DockService
	mu        sync.Mutex
	want      string // the newest label the UI asked for
	badge     string // the label on the dock now
}

// The categories a notification's kind picks. Names are the protocol the
// shell's at:notification-action events carry back, so the UI answers them.
const (
	questionCategory = "agenttunnel.question"
	turnCategory     = "agenttunnel.turn"
)

// attentionCategory is the notification category serving a UI kind: a question
// carries a reply field plus Skip, a finished turn Mark seen; anything else is
// a plain notification with no actions.
func attentionCategory(kind string) string {
	switch kind {
	case "question":
		return questionCategory
	case "finished":
		return turnCategory
	}
	return ""
}

// registerCategories teaches the platform the action buttons notifications can
// carry. Skips match the question card's buttons: the reply field answers, the
// Skip action declines. Returns false when the platform cannot host actions,
// so callers fall back to basic notifications.
func registerCategories(ns *notifications.NotificationService) bool {
	if err := ns.RegisterNotificationCategory(notifications.NotificationCategory{
		ID:               questionCategory,
		HasReplyField:    true,
		ReplyButtonTitle: "Answer",
		ReplyPlaceholder: "Type your answer…",
		Actions:          []notifications.NotificationAction{{ID: "dismiss", Title: "Skip"}},
	}); err != nil {
		return false
	}
	if err := ns.RegisterNotificationCategory(notifications.NotificationCategory{
		ID:      turnCategory,
		Actions: []notifications.NotificationAction{{ID: "seen", Title: "Mark seen"}},
	}); err != nil {
		return false
	}
	return true
}

// isDefaultAction reports whether a response is the notification body's own
// click rather than one of the category's action buttons.
func isDefaultAction(id string) bool {
	return id == "" || id == notifications.DefaultActionIdentifier
}

// notificationAction is what a notification's action button did, forwarded to
// the UI as an at:notification-action event. See lib/notificationActions.ts.
type notificationAction struct {
	ThreadID string `json:"threadId"`
	Action   string `json:"action"`
	Text     string `json:"text,omitempty"`
}

func installAttention(app *application.App) {
	a := &attention{app: app}
	app.Event.On("at:notify", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		title, _ := data["title"].(string)
		body, _ := data["body"].(string)
		threadID, _ := data["threadId"].(string)
		kind, _ := data["kind"].(string)
		if title == "" {
			return
		}
		// Native calls hop to the main thread; never block the event loop on them.
		go a.notify(title, body, threadID, kind)
	})
	app.Event.On("at:badge", func(e *application.CustomEvent) {
		data, _ := e.Data.(map[string]any)
		count, _ := data["count"].(float64)
		working, _ := data["working"].(bool)
		a.mu.Lock()
		a.want = badgeLabel(int(count), working)
		a.mu.Unlock()
		go a.applyBadge()
	})
}

func (a *attention) notifications() *notifications.NotificationService {
	a.notifyOnce.Do(func() {
		ns := notifications.New()
		if err := ns.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
			log.Printf("agenttunnel-desktop: notifications unavailable: %v", err)
			return
		}
		// Clicking the notification body brings the window forward on that
		// thread; an action button runs where the user is, without stealing
		// focus, and the UI applies it (at:notification-action).
		ns.OnNotificationResponse(func(r notifications.NotificationResult) {
			if r.Error != nil {
				return
			}
			threadID, _ := r.Response.UserInfo["threadId"].(string)
			if threadID == "" {
				threadID = strings.TrimPrefix(r.Response.ID, notifyIDPrefix)
			}
			// An action button runs where the user is, without stealing focus;
			// on macOS the reply field submits under the default action
			// identifier with text, so non-empty text is an answer too.
			action, text := r.Response.ActionIdentifier, r.Response.UserText
			if text != "" && isDefaultAction(action) {
				action = "answer"
			}
			if !isDefaultAction(action) {
				if threadID != "" {
					a.app.Event.Emit("at:notification-action", notificationAction{
						ThreadID: threadID,
						Action:   action,
						Text:     text,
					})
				}
				return
			}
			if w := a.app.Window.Current(); w != nil {
				w.Show()
				w.Focus()
			} else if all := a.app.Window.GetAll(); len(all) > 0 {
				all[0].Show()
				all[0].Focus()
			}
			if threadID != "" {
				a.app.Event.Emit("at:notification-open", map[string]any{"threadId": threadID})
			}
		})
		if ok, err := ns.CheckNotificationAuthorization(); err != nil || !ok {
			if ok, err := ns.RequestNotificationAuthorization(); err != nil || !ok {
				log.Printf("agenttunnel-desktop: notifications not authorized: %v", err)
				return
			}
		}
		a.categories = registerCategories(ns)
		a.notifier = ns
	})
	return a.notifier
}

// notifyIDPrefix keys a notification by thread, so a newer one for the same
// thread replaces the older instead of stacking.
const notifyIDPrefix = "agenttunnel-thread-"

func (a *attention) notify(title, body, threadID, kind string) {
	ns := a.notifications()
	if ns == nil {
		return
	}
	options := notifications.NotificationOptions{
		ID:       notifyIDPrefix + threadID,
		Title:    title,
		Body:     body,
		ThreadID: threadID,
		Data:     map[string]any{"threadId": threadID},
	}
	// An act-on notification when its category registered; plain otherwise.
	// With actions carries the same options plus the category, and a platform
	// that cannot host it degrades to the basic notification.
	if category := attentionCategory(kind); category != "" && a.categories {
		options.CategoryID = category
		if err := ns.SendNotificationWithActions(options); err != nil {
			log.Printf("agenttunnel-desktop: send notification: %v", err)
		}
		return
	}
	if err := ns.SendNotification(options); err != nil {
		log.Printf("agenttunnel-desktop: send notification: %v", err)
	}
}

// applyBadge puts the newest requested count on the dock. Updates arrive on
// goroutines in any order; reading want under the lock makes the last request win.
func (a *attention) applyBadge() {
	a.badgeOnce.Do(func() {
		d := dock.New()
		if err := d.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
			log.Printf("agenttunnel-desktop: dock badge unavailable: %v", err)
			return
		}
		a.badger = d
	})
	if a.badger == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	label := a.want
	if label == a.badge {
		return
	}
	var err error
	if label == "" {
		err = a.badger.RemoveBadge()
	} else {
		err = a.badger.SetBadge(label)
	}
	if err == nil {
		a.badge = label
	}
}

// workingBadge is the dock badge while agents run and nothing waits on the user.
const workingBadge = "●"

// badgeLabel is what the dock shows: threads waiting on the user win over the
// working dot, and an empty label clears the badge.
func badgeLabel(count int, working bool) string {
	switch {
	case count > 0:
		return strconv.Itoa(count)
	case working:
		return workingBadge
	}
	return ""
}
