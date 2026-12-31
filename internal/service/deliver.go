package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/b2pacific/rulebreaker/internal/store"
)

// Sender delivers decisions to webhooks. A message can arrive twice, for
// example after a crash, so receivers should look at its id.
type Sender struct {
	Store  store.Store
	Client *http.Client
	Log    *slog.Logger
	// Tries is how often a message is sent before it is given up.
	Tries int
	// Pause is the time before the second try. It doubles each time.
	Pause time.Duration
}

// Client returns a client that does not follow redirects. Unless private is
// set, it does not connect to addresses inside the network either, as anyone
// who can edit a project can choose the address.
func Client(private bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !private {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			a, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if ip := a.Addr().Unmap(); !public(ip) {
				return fmt.Errorf("the webhook leads to the private address %s", ip)
			}
			return nil
		}
	}
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DialContext: d.DialContext, MaxIdleConnsPerHost: 8, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 5 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate()
}

// Run delivers until the context ends. Each project has a loop of its own, so
// that a slow webhook only holds up its own messages.
func (s *Sender) Run(ctx context.Context) {
	var loops sync.WaitGroup
	defer loops.Wait()
	var busy sync.Map // projects that have a loop now
	for {
		projects, err := s.Store.Waiting(ctx, time.Now())
		if err != nil && ctx.Err() == nil {
			s.Log.Error("cannot read messages", "error", err)
		}
		for _, project := range projects {
			if _, running := busy.LoadOrStore(project, true); running {
				continue
			}
			loops.Go(func() {
				defer busy.Delete(project)
				for {
					n, err := s.Once(ctx, project, time.Now())
					if err != nil && ctx.Err() == nil {
						s.Log.Error("cannot read messages", "project", project, "error", err)
					}
					if n == 0 || err != nil {
						return
					}
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Once delivers the messages of a project that are due and says how many there
// were.
func (s *Sender) Once(ctx context.Context, project string, now time.Time) (int, error) {
	ms, err := s.Store.Due(ctx, project, now, now.Add(time.Minute), 32)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	for _, m := range ms {
		wg.Go(func() {
			err := s.send(ctx, m)
			switch {
			case err == nil:
				err = s.Store.Delivered(ctx, m.ID)
			case m.Attempts >= s.Tries:
				err = s.Store.Failed(ctx, m.ID, nil, err.Error())
			default:
				s.Log.Warn("webhook failed", "project", m.Project, "message", m.ID, "attempt", m.Attempts, "error", err)
				next := now.Add(s.Pause << min(m.Attempts-1, 12))
				err = s.Store.Failed(ctx, m.ID, &next, err.Error())
			}
			if err != nil && ctx.Err() == nil {
				s.Log.Error("cannot update a message", "message", m.ID, "error", err)
			}
		})
	}
	wg.Wait()
	return len(ms), nil
}

func (s *Sender) send(ctx context.Context, m store.Message) error {
	p, err := s.Store.Project(ctx, m.Project)
	if err != nil {
		return err
	}
	if p.Webhook == "" {
		return nil // it was switched off
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Webhook, bytes.NewReader(m.Body))
	if err != nil {
		return err
	}
	at := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "rulebreaker")
	req.Header.Set("Rulebreaker-Message", strconv.FormatInt(m.ID, 10))
	req.Header.Set("Rulebreaker-Time", at)
	req.Header.Set("Rulebreaker-Signature", Sign(p.Secret, at, m.Body))
	res, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode/100 != 2 {
		return errors.New("the webhook answered " + res.Status)
	}
	return nil
}

// Sign returns the signature of a message: HMAC-SHA256 of the time, a dot and
// the body, in hex.
func Sign(secret, at string, body []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(at + "."))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}
