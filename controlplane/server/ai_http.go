package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/internal/aichat"
)

const (
	// maxConcurrentAIChats bounds the agents the control plane runs for the AI
	// page at once.
	maxConcurrentAIChats = 2
	aiRequestLimit       = aichat.MaxBytes + 64<<10
	// aiWriteGrace is how long past an answer's timeout a write may still take.
	aiWriteGrace = time.Minute
)

// aiView is the AI page's state: which agent answers and whether it can.
type aiView struct {
	Harness      string   `json:"harness"`
	Model        string   `json:"model,omitempty"`
	Available    bool     `json:"available"`
	Problem      string   `json:"problem,omitempty"`
	Repositories []string `json:"repositories"`
}

func (s *Server) getAI(w http.ResponseWriter, r *http.Request, _ string) {
	settings := s.state().config.AI
	view := aiView{Harness: settings.EffectiveHarness(exec.LookPath), Model: settings.Model, Repositories: []string{}}
	if err := aichat.Available(view.Harness, exec.LookPath); err != nil {
		view.Problem = err.Error()
	} else {
		view.Available = true
	}
	if connected, err := s.intake.ConnectedRepositories(r.Context()); err == nil {
		for _, repository := range connected {
			view.Repositories = append(view.Repositories, repository.Name)
		}
	}
	writeJSON(w, http.StatusOK, view)
}

type aiChatRequest struct {
	Messages []aichat.Message `json:"messages"`
}

// aiChat runs the agent for the last message and streams what it prints as
// newline-delimited JSON events, ending with {"type":"done"}.
func (s *Server) aiChat(w http.ResponseWriter, r *http.Request, name string) {
	var request aiChatRequest
	if !decodeJSON(w, r, aiRequestLimit, &request) {
		return
	}
	if err := aichat.Validate(request.Messages); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	select {
	case s.aiSem <- struct{}{}:
		defer func() { <-s.aiSem }()
	default:
		writeError(w, http.StatusTooManyRequests, errors.New("the AI is answering other chats; try again in a moment"))
		return
	}

	st := s.state()
	settings := st.config.AI
	options := aichat.Options{
		Dir:      filepath.Dir(st.config.Path()),
		Harness:  settings.EffectiveHarness(exec.LookPath),
		Model:    settings.Model,
		Timeout:  settings.AnswerTimeout(),
		Messages: request.Messages,
	}
	if st.config.Path() == "" {
		writeError(w, http.StatusConflict, errors.New("the control plane was not started from a configuration file, so the AI has no configuration directory to work in"))
		return
	}
	options.Repositories = s.aiRepositories(r, st.config)

	actorID, actorName := "", name
	if principal, ok := principalFromRequest(r); ok {
		actorID = principal.TokenID
		if actorID == "" {
			actorID = principal.UserID
		}
	}
	s.audit(r, "ai.chat", actorID, actorName, options.Harness, "started")

	control := http.NewResponseController(w)
	deadline := options.Timeout + aiWriteGrace
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	encoder := json.NewEncoder(w)
	emit := func(event aichat.Event) {
		_ = control.SetWriteDeadline(time.Now().Add(deadline))
		if encoder.Encode(event) == nil {
			_ = control.Flush()
		}
	}
	err := s.ai.Run(r.Context(), options, emit)
	outcome := "succeeded"
	if err != nil {
		outcome = "failed"
	}
	s.audit(r, "ai.chat", actorID, actorName, options.Harness, outcome)
	emit(aichat.Event{Type: "done"})
}

// aiRepositories lists the repositories the agent may read: the connected ones
// whose code host the control plane has a token for.
func (s *Server) aiRepositories(r *http.Request, cfg config.Config) []aichat.Repository {
	connected, err := s.intake.ConnectedRepositories(r.Context())
	if err != nil {
		return nil
	}
	var repositories []aichat.Repository
	for _, repository := range connected {
		settings := cfg.ForgeSettings(repository.Forge)
		if !settings.Configured() {
			continue
		}
		repositories = append(repositories, aichat.Repository{
			Name:   repository.Name,
			Kind:   repository.Forge,
			URL:    settings.URL,
			Token:  settings.Token,
			CAFile: settings.CAFile,
		})
	}
	return repositories
}

// aiReposDir is where the AI page keeps its read-only repository copies: the
// user's cache directory, which is outside the configuration directory the
// agent may write to.
func aiReposDir(configPath string) string {
	if configPath == "" {
		return ""
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(filepath.Dir(configPath)))
	return filepath.Join(cache, "m-factory", "ai-repos", hex.EncodeToString(sum[:6]))
}
