package desktop

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/nikoejento/obhod/internal/pc"
)

// Subscription endpoints (docs/tasks/09-happ-subscriptions.md M6; contract in
// "Subscriptions" in API.md, decisions 45-53). The gateway maps and validates;
// the URL check, the storage and the refreshes are in internal/pc. The URL is
// a secret: it is passed to the engine and nowhere else. No response, event or
// log line of this file holds it, and the request body is never logged.

// maxSubscriptionURL is decision 47's 2 KiB URL limit (the engine enforces the
// same limit; the gateway refuses a longer URL before the call).
const maxSubscriptionURL = 2 << 10

// Codes of the subscription calls (the others are shared with the server calls).
const (
	codeSubEncrypted = "subscription_encrypted"
	codeSubManaged   = "subscription_managed"
)

// Fixed sentences for the subscription calls; the engine's own sentences (a
// UserMessage method) win where it gives one.
const (
	msgSubEncrypted = "This is an encrypted Happ link. Ask your provider for the plain subscription URL."
	msgSubNotFound  = "There is no such subscription."
)

// subscriptionBody is the Subscription object of the API. It has no URL, path,
// query or token: pc.Subscription has none to give.
type subscriptionBody struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Host          string            `json:"host"`
	AddedAt       time.Time         `json:"addedAt"`
	State         string            `json:"state"`
	AutoUpdate    bool              `json:"autoUpdate"`
	IntervalHours int               `json:"intervalHours"`
	LastAttemptAt time.Time         `json:"lastAttemptAt"`
	LastSuccessAt time.Time         `json:"lastSuccessAt"`
	NextUpdateAt  time.Time         `json:"nextUpdateAt"`
	LastError     string            `json:"lastError"`
	Usage         *usageBody        `json:"usage"`
	Counts        subscriptionCount `json:"counts"`
}

type usageBody struct {
	Upload   int64     `json:"upload"`
	Download int64     `json:"download"`
	Total    int64     `json:"total"`
	Expire   time.Time `json:"expire"`
}

type subscriptionCount struct {
	Servers            int `json:"servers"`
	SkippedUnsupported int `json:"skippedUnsupported"`
	SkippedInvalid     int `json:"skippedInvalid"`
	SkippedDuplicate   int `json:"skippedDuplicate"`
	Truncated          int `json:"truncated"`
	Ignored            int `json:"ignored"`
}

// subscriptionEventBody is the payload of the subscription event: the id, the
// state, the result code and counts only, never a name, host or URL.
type subscriptionEventBody struct {
	ID     string            `json:"id"`
	State  string            `json:"state"`
	Result string            `json:"result"`
	Counts subscriptionCount `json:"counts"`
}

func toCounts(c pc.SubscriptionCounts) subscriptionCount {
	return subscriptionCount{Servers: c.Servers, SkippedUnsupported: c.SkippedUnsupported, SkippedInvalid: c.SkippedInvalid,
		SkippedDuplicate: c.SkippedDuplicate, Truncated: c.Truncated, Ignored: c.Ignored}
}

func toSubscriptionBody(s pc.Subscription) subscriptionBody {
	b := subscriptionBody{
		ID: s.ID, Name: s.Name, Host: s.Host, AddedAt: s.AddedAt.UTC(), State: s.State, AutoUpdate: s.AutoUpdate,
		IntervalHours: s.IntervalHours, LastAttemptAt: s.LastAttemptAt.UTC(), LastSuccessAt: s.LastSuccessAt.UTC(),
		NextUpdateAt: s.NextUpdateAt.UTC(), LastError: s.LastError, Counts: toCounts(s.Counts),
	}
	if u := s.Usage; u != nil {
		b.Usage = &usageBody{Upload: u.Upload, Download: u.Download, Total: u.Total, Expire: u.Expire.UTC()}
	}
	return b
}

func subscriptionEventPayload(ev pc.SubscriptionEvent) subscriptionEventBody {
	return subscriptionEventBody{ID: ev.ID, State: ev.State, Result: ev.Result, Counts: toCounts(ev.Counts)}
}

type addSubscriptionRequest struct {
	URL        string `json:"url"`
	Name       string `json:"name"`
	AutoUpdate *bool  `json:"autoUpdate"`
}

type editSubscriptionRequest struct {
	Name       *string `json:"name"`
	AutoUpdate *bool   `json:"autoUpdate"`
}

func (s *server) getSubscriptions(w http.ResponseWriter, r *http.Request) {
	list, err := s.eng.Subscriptions()
	if err != nil {
		s.subscriptionError(w, r, err)
		return
	}
	out := make([]subscriptionBody, 0, len(list))
	for _, sub := range list {
		out = append(out, toSubscriptionBody(sub))
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *server) postSubscription(w http.ResponseWriter, r *http.Request) {
	var req addSubscriptionRequest
	if !s.decodeBody(w, r, &req) {
		return
	}
	u := strings.TrimSpace(req.URL)
	if u == "" {
		s.writeError(w, http.StatusBadRequest, codeBadRequest, "url must be the subscription's https:// address.")
		return
	}
	if len(u) > maxSubscriptionURL {
		s.writeError(w, http.StatusUnprocessableEntity, codeInvalidInput, "The subscription URL is too long.")
		return
	}
	if req.Name != "" && !validServerName(req.Name) {
		s.writeError(w, http.StatusBadRequest, codeBadRequest, "name must be 1 to 60 printable characters.")
		return
	}
	auto := true // decision 48
	if req.AutoUpdate != nil {
		auto = *req.AutoUpdate
	}
	sub, err := s.eng.AddSubscription(r.Context(), req.URL, req.Name, auto)
	if err != nil {
		s.subscriptionError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusAccepted, toSubscriptionBody(sub))
}

func (s *server) patchSubscription(w http.ResponseWriter, r *http.Request) {
	var req editSubscriptionRequest
	if !s.decodeBody(w, r, &req) {
		return
	}
	if req.Name == nil && req.AutoUpdate == nil {
		s.writeError(w, http.StatusBadRequest, codeBadRequest, "Send name, autoUpdate or both.")
		return
	}
	// An empty name goes back to the provider's title; any other must be valid.
	if req.Name != nil && *req.Name != "" && !validServerName(*req.Name) {
		s.writeError(w, http.StatusBadRequest, codeBadRequest, "name must be 1 to 60 printable characters.")
		return
	}
	sub, err := s.eng.EditSubscription(r.PathValue("id"), req.Name, req.AutoUpdate)
	if errors.Is(err, pc.ErrInvalidInput) { // only the name can be wrong here: the contract's 400
		s.writeError(w, http.StatusBadRequest, codeBadRequest, "name must be 1 to 60 printable characters.")
		return
	}
	if err != nil {
		s.subscriptionError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, toSubscriptionBody(sub))
}

func (s *server) postRefreshSubscription(w http.ResponseWriter, r *http.Request) {
	if !s.decodeBody(w, r, &struct{}{}) {
		return
	}
	sub, err := s.eng.RefreshSubscription(r.PathValue("id"))
	if err != nil {
		s.subscriptionError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusAccepted, toSubscriptionBody(sub))
}

func (s *server) deleteSubscription(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.DeleteSubscription(r.Context(), r.PathValue("id")); err != nil {
		s.subscriptionError(w, r, err)
		return
	}
	s.writeJSON(w, http.StatusOK, okBody{OK: true})
}

// safeSentence is the engine's fixed sentence of err (a UserMessage method),
// else def. No other error text reaches a client.
func safeSentence(err error, def string) string {
	var um userMessage
	if errors.As(err, &um) {
		if m := um.UserMessage(); m != "" {
			return m
		}
	}
	return def
}

// subscriptionError answers a failed subscription call with a fixed code and
// sentence. The error text is never used: an engine error could quote the URL.
func (s *server) subscriptionError(w http.ResponseWriter, r *http.Request, err error) {
	say := func(def string) string { return safeSentence(err, def) }
	switch {
	case errors.Is(err, pc.ErrSubscriptionEncrypted):
		s.writeError(w, http.StatusUnprocessableEntity, codeSubEncrypted, say(msgSubEncrypted))
	case errors.Is(err, pc.ErrInvalidInput):
		s.writeError(w, http.StatusUnprocessableEntity, codeInvalidInput, say("The subscription URL must be an https:// address without a user name or password."))
	case errors.Is(err, pc.ErrDuplicate):
		s.writeError(w, http.StatusConflict, codeDuplicate, say("This subscription is already in the list."))
	case errors.Is(err, pc.ErrSubscriptionLimit):
		s.writeError(w, http.StatusConflict, codeLimit, say("There are already 5 subscriptions. Remove one first."))
	case errors.Is(err, pc.ErrSubscriptionNotFound), errors.Is(err, pc.ErrServerNotFound):
		s.writeError(w, http.StatusNotFound, codeNotFound, msgSubNotFound)
	case errors.Is(err, pc.ErrSubscriptionBusy):
		s.writeError(w, http.StatusConflict, codeBusy, "This subscription is being updated.")
	case errors.Is(err, pc.ErrBusy):
		s.writeError(w, http.StatusConflict, codeBusy, "One of this subscription's servers is in use, or the engine is busy connecting or disconnecting. Try again in a moment.")
	case s.runCtx.Err() != nil:
		s.writeError(w, http.StatusServiceUnavailable, codeUnreachable, "The engine is shutting down.")
	default:
		s.log.Error("subscription call failed; see the engine log", "path", loggedPath(r.URL.Path))
		s.writeError(w, http.StatusInternalServerError, codeInternal, "Something went wrong inside the engine.")
	}
}
