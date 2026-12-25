package assist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Open returns the model that a name like "anthropic:claude-opus-5-6",
// "ollama:qwen3:14b" or "claude-code:claude-opus-5-6" stands for.
func Open(name string) (Model, error) {
	kind, model, _ := strings.Cut(name, ":")
	switch kind {
	case "anthropic":
		if model == "" {
			model = "claude-opus-5-6"
		}
		return &claude{anthropic.NewClient(), model}, nil
	case "ollama":
		if model == "" {
			return nil, errors.New("which model? For example ollama:qwen3:14b")
		}
		base := os.Getenv("OLLAMA_HOST")
		if base == "" {
			base = "127.0.0.1:11434"
		}
		if !strings.Contains(base, "://") {
			base = "http://" + base
		}
		return &ollama{strings.TrimRight(base, "/"), model}, nil
	case "claude-code":
		if model == "" {
			model = "claude-opus-5-6"
		}
		path, err := exec.LookPath("claude")
		if err != nil {
			return nil, errors.New("the program claude was not found")
		}
		return &claudeCode{path, model}, nil
	}
	return nil, fmt.Errorf("unknown model %q; it must start with anthropic:, ollama: or claude-code", name)
}

type claude struct {
	client anthropic.Client
	model  string
}

func (c *claude) Name() string { return "anthropic:" + c.model }

func (c *claude) Answer(ctx context.Context, system string, turns []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	p := anthropic.BetaMessageNewParams{
		Model: c.model, MaxTokens: 32000,
		System:       []anthropic.BetaTextBlockParam{{Text: system, CacheControl: anthropic.NewBetaCacheControlEphemeralParam()}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: "medium"},
		// Rules about fraud and attacks can look like the thing they prevent.
		// If a safety classifier declines, another model answers in the call.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	}
	for i, t := range turns {
		block := anthropic.NewBetaTextBlock(t)
		if i%2 == 0 {
			p.Messages = append(p.Messages, anthropic.NewBetaUserMessage(block))
		} else {
			p.Messages = append(p.Messages, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: []anthropic.BetaContentBlockParamUnion{block}}})
		}
	}
	stream := c.client.Beta.Messages.NewStreaming(ctx, p)
	var msg anthropic.BetaMessage
	for stream.Next() {
		if err := msg.Accumulate(stream.Current()); err != nil {
			return "", errors.Join(fmt.Errorf("read model stream: %w", err), stream.Close())
		}
	}
	if err := errors.Join(stream.Err(), stream.Close()); err != nil {
		return "", fmt.Errorf("claude: %w", err)
	}
	if msg.StopReason != anthropic.BetaStopReasonEndTurn {
		return "", fmt.Errorf("%w: claude stopped with %s", ErrAnswer, msg.StopReason)
	}
	var b strings.Builder
	for _, x := range msg.Content {
		if t, ok := x.AsAny().(anthropic.BetaTextBlock); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String(), nil
}

type ollama struct{ base, model string }

func (o *ollama) Name() string { return "ollama:" + o.model }

func (o *ollama) Answer(ctx context.Context, system string, turns []string) (string, error) {
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	msgs := []message{{"system", system}}
	for i, t := range turns {
		msgs = append(msgs, message{[]string{"user", "assistant"}[i%2], t})
	}
	body, err := json.Marshal(map[string]any{
		"model": o.model, "messages": msgs, "stream": false, "keep_alive": "10m",
		// Small models think for minutes. The parser and the solver find most
		// mistakes faster.
		"think":   false,
		"options": map[string]any{"num_ctx": 16384, "num_predict": 6000, "temperature": 0.2},
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req) // #nosec G704 -- the operator chooses the address
	if err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err := errors.Join(err, res.Body.Close()); err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ollama: %s: %s", res.Status, bytes.TrimSpace(data))
	}
	var out struct {
		Message message `json:"message"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("ollama: %w", err)
	}
	return out.Message.Content, nil
}

// claudeCode uses the Claude Code program and its login, without any tools.
type claudeCode struct{ path, model string }

func (c *claudeCode) Name() string { return "claude-code:" + c.model }

func (c *claudeCode) Answer(ctx context.Context, system string, turns []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	// Each call is a new session, so the conversation goes into one text.
	text := turns[0]
	for i, t := range turns[1:] {
		text += "\n\n" + []string{"[You answered]", "[Reply to your answer]"}[i%2] + "\n" + t
	}
	cmd := exec.CommandContext(ctx, c.path, "--print", "--output-format", "json", "--model", c.model, // #nosec G204 -- the operator chooses the model
		"--system-prompt", system, "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--disable-slash-commands", "--no-session-persistence")
	cmd.Dir, cmd.Stdin = os.TempDir(), strings.NewReader(text)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDECODE=") && !strings.HasPrefix(e, "CLAUDE_CODE_ENTRYPOINT=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	data, err := cmd.Output()
	var out struct {
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	if json.Unmarshal(data, &out) != nil {
		return "", fmt.Errorf("claude code: %w", errors.Join(ErrAnswer, err))
	}
	if out.IsError {
		return "", fmt.Errorf("claude code: %s", out.Result)
	}
	return out.Result, nil
}
