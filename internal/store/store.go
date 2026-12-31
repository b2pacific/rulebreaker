// Package store keeps projects, versions of rules, events and decisions.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Errors that callers tell apart.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("it exists already")
)

// Project is a set of rules with its own events.
type Project struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Live    int       `json:"live"`   // version that decides, or 0
	Silent  int       `json:"silent"` // version that only watches, or 0
	Webhook string    `json:"webhook"`
	Secret  string    `json:"-"` // signs webhooks
}

// Version is a saved state of the rules. It never changes, apart from being
// approved.
type Version struct {
	Number   int        `json:"number"`
	Source   string     `json:"source"`
	Note     string     `json:"note"`
	Author   string     `json:"author"`
	Created  time.Time  `json:"created"`
	Approver string     `json:"approver,omitempty"`
	Approved *time.Time `json:"approved,omitempty"`
}

// Event is an event with the decision that it got.
type Event struct {
	Seq      int64           `json:"seq"`
	ID       string          `json:"id,omitempty"`
	At       time.Time       `json:"at"` // when it counted
	Body     json.RawMessage `json:"event"`
	Version  int             `json:"version"`
	Decision json.RawMessage `json:"decision"`
	Silent   int             `json:"silent,omitempty"`
	Watched  json.RawMessage `json:"watched,omitempty"` // decision of the silent version
	Outcomes []string        `json:"-"`
}

// Message waits to be delivered.
type Message struct {
	ID       int64
	Project  string
	Body     json.RawMessage
	Attempts int
}

// Entry says who did what.
type Entry struct {
	At   time.Time `json:"at"`
	Who  string    `json:"who"`
	What string    `json:"what"`
}

// Filter selects events, the newest first.
type Filter struct {
	Before  int64 // sequence number, or 0
	Outcome string
	Limit   int
}

// Store is safe for concurrent use.
type Store interface {
	CreateProject(ctx context.Context, p Project) error
	Projects(ctx context.Context) ([]Project, error)
	Project(ctx context.Context, id string) (Project, error)
	// UpdateProject stores the versions, the webhook and the secret, and adds
	// an entry to the log.
	UpdateProject(ctx context.Context, p Project, e Entry) error

	// AddVersion gives the version its number.
	AddVersion(ctx context.Context, project string, v Version) (Version, error)
	Versions(ctx context.Context, project string) ([]Version, error)
	Version(ctx context.Context, project string, number int) (Version, error)
	Approve(ctx context.Context, project string, number int, by string, at time.Time) error

	// AddEvent stores an event and, if there is one, a message about it.
	// It returns ErrExists if the project has an event with this id.
	AddEvent(ctx context.Context, project string, e Event, message json.RawMessage) (int64, error)
	EventByID(ctx context.Context, project, id string) (Event, error)
	Events(ctx context.Context, project string, f Filter) ([]Event, error)
	// Each calls f with the events of a time span, the oldest first.
	Each(ctx context.Context, project string, from, to time.Time, f func(Event) error) error

	// Waiting names the projects that have messages to deliver.
	Waiting(ctx context.Context, now time.Time) ([]string, error)
	// Due returns messages of a project to deliver and hides them until the
	// given time.
	Due(ctx context.Context, project string, now, until time.Time, limit int) ([]Message, error)
	Delivered(ctx context.Context, id int64) error
	// Failed keeps a message for later, or gives up on it.
	Failed(ctx context.Context, id int64, next *time.Time, why string) error

	Log(ctx context.Context, project string, limit int) ([]Entry, error)
	Close()
}
