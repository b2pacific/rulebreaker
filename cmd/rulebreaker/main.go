// Command rulebreaker runs rules on events and looks for ways to break them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/b2pacific/rulebreaker/internal/assist"
	"github.com/b2pacific/rulebreaker/internal/kafka"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/probe"
	"github.com/b2pacific/rulebreaker/internal/server"
	"github.com/b2pacific/rulebreaker/internal/service"
	"github.com/b2pacific/rulebreaker/internal/store"
	"github.com/b2pacific/rulebreaker/ui"
)

const usage = `rulebreaker runs rules on events and looks for ways to break them.

  rulebreaker serve [flags]              start the server and the web interface
  rulebreaker check [flags] FILE         look for loopholes and useless rules
  rulebreaker compare [flags] OLD NEW    show what a change of the rules changes
  rulebreaker fmt FILE                   check the text and print it in the usual form

"check" ends with status 1 if a promise can be broken or could not be checked,
so it fits into CI.
Use "rulebreaker COMMAND -h" for the flags.
`

var errFound = errors.New("a promise can be broken or could not be checked")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout)
	switch {
	case err == nil || errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errFound):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "rulebreaker:", err)
		os.Exit(2)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	switch args[0] {
	case "serve":
		return serve(ctx, args[1:])
	case "check":
		return check(ctx, args[1:], out)
	case "compare":
		return compare(ctx, args[1:], out)
	case "fmt":
		return format(args[1:], out)
	case "help", "-h", "--help":
		_, err := io.WriteString(out, usage)
		return err
	}
	return fmt.Errorf("there is no command %q; try rulebreaker help", args[0])
}

func probeFlags(f *flag.FlagSet) *probe.Options {
	o := &probe.Options{}
	f.StringVar(&o.Solver, "solver", "z3", "`path` of the Z3 solver")
	f.IntVar(&o.Events, "events", 25, "longest sequence of events to try")
	f.DurationVar(&o.Budget, "budget", 20*time.Second, "time for each check")
	return o
}

func load(name string) (*lang.Program, error) {
	b, err := os.ReadFile(name) // #nosec G304 G703 -- the user names the file
	if err != nil {
		return nil, err
	}
	p, err := lang.Load(string(b))
	var ps lang.Problems
	if errors.As(err, &ps) {
		var lines []string
		for _, x := range ps {
			lines = append(lines, fmt.Sprintf("%s:%d:%d: %s", name, x.Line, x.Col, x.Message))
		}
		return nil, errors.New(strings.Join(lines, "\n"))
	}
	return p, err
}

func check(ctx context.Context, args []string, out io.Writer) error {
	f := flag.NewFlagSet("check", flag.ContinueOnError)
	o := probeFlags(f)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return errors.New("usage: rulebreaker check [flags] FILE")
	}
	p, err := load(f.Arg(0))
	if err != nil {
		return err
	}
	rs, err := probe.Check(ctx, p, *o)
	if err != nil {
		return err
	}
	return report(out, rs)
}

func compare(ctx context.Context, args []string, out io.Writer) error {
	f := flag.NewFlagSet("compare", flag.ContinueOnError)
	o := probeFlags(f)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 2 {
		return errors.New("usage: rulebreaker compare [flags] OLD NEW")
	}
	before, err := load(f.Arg(0))
	if err != nil {
		return err
	}
	after, err := load(f.Arg(1))
	if err != nil {
		return err
	}
	rs, err := probe.Compare(ctx, before, after, *o)
	if err != nil {
		return err
	}
	return report(out, rs)
}

func report(out io.Writer, rs []probe.Result) error {
	var b strings.Builder
	broken := false
	for _, r := range rs {
		fmt.Fprintf(&b, "%-8s %-9s %s: %s\n", r.Level, r.Check, r.Name, r.Message)
		if broken = broken || r.Level == probe.Problem || r.Unchecked(); r.Level == probe.OK {
			continue
		}
		for _, s := range r.Trace {
			fmt.Fprintf(&b, "           %s %s", s.Event.At.Format("Mon 15:04:05"), s.Event.Type)
			for _, k := range sorted(s.Event.Fields) {
				fmt.Fprintf(&b, " %s=%s", k, s.Event.Fields[k])
			}
			b.WriteString(" -> " + given(s.Decision.Given))
			if s.Before != nil {
				b.WriteString(" (old version: " + given(s.Before.Given) + ")")
			}
			b.WriteString("\n")
		}
	}
	if _, err := io.WriteString(out, b.String()); err != nil {
		return err
	}
	if broken {
		return errFound
	}
	return nil
}

func format(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: rulebreaker fmt FILE")
	}
	p, err := load(args[0])
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, lang.Format(p.Source, p.File))
	return err
}

func serve(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	o := probeFlags(f)
	listen := f.String("listen", "127.0.0.1:8088", "`address` to listen on")
	model := f.String("model", os.Getenv("RULEBREAKER_MODEL"), "`model` for the helper, such as ollama:qwen3:14b, anthropic:claude-opus-5-6 or claude-code")
	private := f.Bool("private-webhooks", false, "let webhooks reach addresses inside the network")
	in := f.String("kafka-in", "rulebreaker.events", "`topic` with events, if KAFKA_BROKERS is set")
	decisions := f.String("kafka-out", "rulebreaker.decisions", "`topic` for decisions, may be empty")
	f.Usage = func() {
		_, _ = fmt.Fprint(f.Output(), "Usage: rulebreaker serve [flags]\n\nEnvironment:\n"+
			"  DATABASE_URL         Postgres; without it everything is lost at the end\n"+
			"  RULEBREAKER_TOKENS   who may connect, as name:token,name:token\n"+
			"  KAFKA_BROKERS        host:port,host:port\n\nFlags:\n")
		f.PrintDefaults()
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	tokens, people, err := parseTokens(os.Getenv("RULEBREAKER_TOKENS"))
	if err != nil {
		return err
	}
	if len(tokens) == 0 && !loopback(*listen) {
		return fmt.Errorf("anyone who reaches %s could change the rules; set RULEBREAKER_TOKENS first", *listen)
	}

	var st store.Store = store.NewMemory()
	if url := os.Getenv("DATABASE_URL"); url != "" {
		if st, err = store.Open(ctx, url); err != nil {
			return err
		}
	} else {
		log.Warn("DATABASE_URL is not set, so everything is lost when the program ends")
	}
	defer st.Close()

	s := &server.Server{Service: service.New(st), Probe: *o, Tokens: tokens, Log: log}
	s.Service.TwoPeople = people > 1
	if s.UI, err = fs.Sub(ui.Dist, "dist"); err != nil {
		return err
	}
	if *model != "" {
		if s.Model, err = assist.Open(*model); err != nil {
			return err
		}
	}
	if err := probe.Available(o.Solver); err != nil {
		log.Warn("rules cannot be checked", "error", err)
	} else if old := probe.Old(ctx, o.Solver); old != "" {
		log.Warn(old)
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer stop()
	sender := &service.Sender{Store: st, Client: service.Client(*private), Log: log, Tries: 10, Pause: 2 * time.Second}
	wg.Go(func() { sender.Run(ctx) })
	failed := make(chan error, 3)
	if db, ok := st.(*store.Postgres); ok {
		wg.Go(func() {
			if err := db.Watch(ctx, 5*time.Second); err != nil {
				failed <- err
			}
		})
	}
	if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
		b := &kafka.Bridge{Service: s.Service, Brokers: strings.Split(brokers, ","), In: *in, Out: *decisions, Group: "rulebreaker", Log: log}
		wg.Go(func() {
			if err := b.Run(ctx); err != nil {
				failed <- err
			}
		})
	}
	web := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() { failed <- web.Serve(listener) }()
	log.Info("ready", "address", "http://"+listener.Addr().String())

	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return errors.Join(err, web.Shutdown(end))
}

func loopback(address string) bool {
	host, _, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	return err == nil && (host == "localhost" || ip != nil && ip.IsLoopback())
}

// parseTokens reads "ann:secret,bob:secret" and counts the people.
func parseTokens(s string) (map[string]string, int, error) {
	out, people := map[string]string{}, map[string]bool{}
	if s == "" {
		return out, 0, nil
	}
	for _, x := range strings.Split(s, ",") {
		name, token, _ := strings.Cut(strings.TrimSpace(x), ":")
		if name == "" || len(token) < 16 {
			return nil, 0, errors.New("RULEBREAKER_TOKENS must look like name:token,name:token, with tokens of at least 16 characters")
		}
		if out[token] != "" {
			return nil, 0, errors.New("RULEBREAKER_TOKENS has the same token twice")
		}
		out[token], people[name] = name, true
	}
	return out, len(people), nil
}
