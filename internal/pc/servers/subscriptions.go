package servers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Subscriptions (docs/tasks/09-happ-subscriptions.md M3, API.md "Subscriptions").
// The URL is a secret: it is stored only in subscriptions.json (0600) and
// never put in an error, a summary or index.json.

const subsName = "subscriptions.json"

// Subscription is the stored, non-secret summary. It never has the URL.
type Subscription struct {
	ID            string    // 16 hex characters, RandomID
	Name          string    // user's name, else profile-title, else "Subscription N"
	NameSet       bool      // the user chose the name; a profile-title never replaces it
	Host          string    // the URL's host name, for display behind a reveal (decision 17)
	AddedAt       time.Time //
	AutoUpdate    bool      // default true (decision 48)
	IntervalHours int       // from profile-update-interval as stored (0 = not sent); pc clamps it
	Usage         *Usage    // nil when the provider sent none
	LastAttemptAt time.Time // zero = never
	LastSuccessAt time.Time // zero = never
	LastError     string    // "" or a lastError code; set by RecordAttempt
	Counts        Counts    // of the last successful refresh
}

// Usage is the provider's subscription-userinfo.
type Usage struct {
	Upload   int64     `json:"upload"`
	Download int64     `json:"download"`
	Total    int64     `json:"total"`  // bytes; 0 = unlimited
	Expire   time.Time `json:"expire"` // zero = no expiry
}

// Update is what a successful refresh records besides the servers.
type Update struct {
	At            time.Time
	Title         string // profile-title after Merge; used as Name unless NameSet
	IntervalHours int
	Usage         *Usage
	Counts        Counts // ParseList's counts plus pc's dry-run failures
}

// ApplyResult says what ApplySubscription changed.
type ApplyResult struct {
	Added, Updated, Removed, Unchanged int
	StaleMarked                        int    // active servers kept with Stale (at most 1)
	ActiveChanged                      bool   // the active server's stored outbound was replaced: pc must re-apply it
	Counts                             Counts // as stored (SkippedDuplicate includes cross-owner duplicates)
}

type subsFile struct {
	Subscriptions []subEntry `json:"subscriptions"`
}

// subEntry is one subscription in subscriptions.json, the only file with the URL.
type subEntry struct {
	ID            string    `json:"id"`
	URL           string    `json:"url"`
	Name          string    `json:"name"`
	NameSet       bool      `json:"nameSet"`
	Host          string    `json:"host"`
	AddedAt       time.Time `json:"addedAt"`
	AutoUpdate    bool      `json:"autoUpdate"`
	IntervalHours int       `json:"intervalHours"`
	Usage         *Usage    `json:"usage"`
	LastAttemptAt time.Time `json:"lastAttemptAt"`
	LastSuccessAt time.Time `json:"lastSuccessAt"`
	LastError     string    `json:"lastError"`
	Counts        Counts    `json:"counts"`
	// Title is the provider's profile-title of the last successful refresh
	// ("" when none); the name goes back to it when the user clears theirs.
	Title string `json:"title,omitempty"`
}

func (e subEntry) summary() Subscription {
	var u *Usage
	if e.Usage != nil {
		c := *e.Usage
		u = &c
	}
	return Subscription{
		ID: e.ID, Name: e.Name, NameSet: e.NameSet, Host: e.Host, AddedAt: e.AddedAt, AutoUpdate: e.AutoUpdate,
		IntervalHours: e.IntervalHours, Usage: u, LastAttemptAt: e.LastAttemptAt, LastSuccessAt: e.LastSuccessAt,
		LastError: e.LastError, Counts: e.Counts,
	}
}

func errNoSubscription() error { return newError(ErrNotFound, "There is no such subscription.") }

func (s *Store) subsPath() string { return filepath.Join(s.dir, subsName) }

// loadSubscriptions reads subscriptions.json: missing means none, corrupt is
// an error (never silently reset).
func (s *Store) loadSubscriptions() error {
	b, err := s.fs.ReadFile(s.subsPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("servers: read subscriptions: %w", err)
	}
	var f subsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return errors.New("servers: the subscriptions file is not valid")
	}
	seen := map[string]bool{}
	for _, e := range f.Subscriptions {
		if !validID(e.ID) || seen[e.ID] {
			return errors.New("servers: the subscriptions file is not valid")
		}
		seen[e.ID] = true
	}
	s.subs = f
	return nil
}

// writeSubs stores f atomically, mode 0600.
func (s *Store) writeSubs(f subsFile) error {
	if f.Subscriptions == nil {
		f.Subscriptions = []subEntry{}
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return s.fs.WriteFileAtomic(s.subsPath(), append(b, '\n'), fileMode)
}

func (s *Store) findSub(id string) int {
	for i, e := range s.subs.Subscriptions {
		if e.ID == id {
			return i
		}
	}
	return -1
}

// copySubs returns a copy of the subscription list that can be changed.
func (s *Store) copySubs() subsFile {
	return subsFile{Subscriptions: append([]subEntry(nil), s.subs.Subscriptions...)}
}

// Subscriptions lists the subscriptions, oldest first; never nil.
func (s *Store) Subscriptions() ([]Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Subscription, 0, len(s.subs.Subscriptions))
	for _, e := range s.subs.Subscriptions {
		out = append(out, e.summary())
	}
	return out, nil
}

// GetSubscription returns one subscription.
func (s *Store) GetSubscription(id string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findSub(id)
	if !validID(id) || i < 0 {
		return Subscription{}, errNoSubscription()
	}
	return s.subs.Subscriptions[i].summary(), nil
}

// SubscriptionURL returns the stored URL of id. Only the composition module
// uses it to fetch; the gateway never gets it.
func (s *Store) SubscriptionURL(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findSub(id)
	if !validID(id) || i < 0 {
		return "", errNoSubscription()
	}
	return s.subs.Subscriptions[i].URL, nil
}

// AddSubscription stores a new subscription with no servers. rawURL must
// already pass subfetch.CheckURL (pc calls it); here only its length, its host
// and an exact-match duplicate are checked. name is optional.
func (s *Store) AddSubscription(rawURL, name string, autoUpdate bool) (Subscription, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return Subscription{}, invalid("The subscription URL is empty.")
	}
	if len(rawURL) > MaxURLBytes {
		return Subscription{}, invalid("The subscription URL is too long.")
	}
	u, err := url.Parse(rawURL) // the error quotes the URL: dropped
	if err != nil || u.Hostname() == "" {
		return Subscription{}, invalid("The subscription URL is not valid.")
	}
	if name != "" && !ValidName(name) {
		return Subscription{}, invalid("The name must be 1 to 60 printable characters.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.subs.Subscriptions {
		if e.URL == rawURL {
			return Subscription{}, newError(ErrDuplicate, "This subscription is already in the list.")
		}
	}
	if len(s.subs.Subscriptions) >= MaxSubscriptions {
		return Subscription{}, newError(ErrSubscriptionLimit, "There are already 5 subscriptions. Remove one first.")
	}
	e := subEntry{
		ID: s.freshID(nil), URL: rawURL, Name: name, NameSet: name != "", Host: strings.ToLower(u.Hostname()),
		AddedAt: s.now().UTC().Truncate(time.Second), AutoUpdate: autoUpdate,
	}
	if e.Name == "" {
		used := map[string]bool{}
		for _, o := range s.subs.Subscriptions {
			used[o.Name] = true
		}
		e.Name = nextName("Subscription", len(s.subs.Subscriptions)+1, used)
	}
	next := s.copySubs()
	next.Subscriptions = append(next.Subscriptions, e)
	if err := s.writeSubs(next); err != nil {
		return Subscription{}, fmt.Errorf("servers: store subscriptions: %w", err)
	}
	s.subs = next
	return e.summary(), nil
}

// EditSubscription changes the name (which then is the user's) and the
// auto-update flag; nil leaves a field unchanged. An empty name clears the
// user's name: the provider's title is used again, else "Subscription N".
func (s *Store) EditSubscription(id string, name *string, autoUpdate *bool) (Subscription, error) {
	if name != nil && *name != "" && !ValidName(*name) {
		return Subscription{}, invalid("The name must be 1 to 60 printable characters.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findSub(id)
	if !validID(id) || i < 0 {
		return Subscription{}, errNoSubscription()
	}
	next := s.copySubs()
	e := &next.Subscriptions[i]
	switch {
	case name == nil:
	case *name != "":
		e.Name, e.NameSet = *name, true
	case e.Title != "":
		e.Name, e.NameSet = e.Title, false
	default:
		used := map[string]bool{}
		for j, o := range next.Subscriptions {
			if j != i {
				used[o.Name] = true
			}
		}
		e.Name, e.NameSet = nextName("Subscription", i+1, used), false
	}
	if autoUpdate != nil {
		e.AutoUpdate = *autoUpdate
	}
	if err := s.writeSubs(next); err != nil {
		return Subscription{}, fmt.Errorf("servers: store subscriptions: %w", err)
	}
	s.subs = next
	return next.Subscriptions[i].summary(), nil
}

// validCode accepts a lastError code: a short lowercase word with "_", so no
// error text (which might quote the URL) can be stored by mistake.
func validCode(code string) bool {
	if code == "" || len(code) > 32 {
		return false
	}
	for _, r := range code {
		if !(r >= 'a' && r <= 'z' || r == '_') {
			return false
		}
	}
	return true
}

// RecordAttempt stores a failed refresh: LastAttemptAt and LastError only;
// the servers are untouched.
func (s *Store) RecordAttempt(subID string, at time.Time, code string) error {
	if !validCode(code) {
		return invalid("The refresh result code is not valid.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findSub(subID)
	if !validID(subID) || i < 0 {
		return errNoSubscription()
	}
	next := s.copySubs()
	next.Subscriptions[i].LastAttemptAt = at.UTC().Truncate(time.Second)
	next.Subscriptions[i].LastError = code
	if err := s.writeSubs(next); err != nil {
		return fmt.Errorf("servers: store subscriptions: %w", err)
	}
	s.subs = next
	return nil
}

// DeleteSubscription removes the subscription and all its servers: the index
// first, then subscriptions.json, then the server files. If one of its servers
// is active the mark is cleared and its id returned in activeRemoved (pc
// refuses that while connected).
func (s *Store) DeleteSubscription(id string) (activeRemoved string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.findSub(id)
	if !validID(id) || i < 0 {
		return "", errNoSubscription()
	}
	nextIdx := indexFile{Active: s.idx.Active, Servers: []indexEntry{}}
	var gone []string
	for _, e := range s.idx.Servers {
		if e.Subscription == id {
			gone = append(gone, e.ID)
			if e.ID == nextIdx.Active {
				activeRemoved, nextIdx.Active = e.ID, ""
			}
			continue
		}
		nextIdx.Servers = append(nextIdx.Servers, e)
	}
	if err := s.writeIndex(nextIdx); err != nil {
		return "", fmt.Errorf("servers: store index: %w", err)
	}
	s.idx = nextIdx
	next := s.copySubs()
	next.Subscriptions = append(next.Subscriptions[:i:i], next.Subscriptions[i+1:]...)
	if err := s.writeSubs(next); err != nil {
		return activeRemoved, fmt.Errorf("servers: store subscriptions: %w", err)
	}
	s.subs = next
	for _, sid := range gone {
		_ = s.fs.Remove(s.file(sid)) // a failure leaves an orphan for the next New
	}
	return activeRemoved, nil
}

// PutOutbound replaces the stored <id>.json without a dry run. It is for pc's
// rollback of a failed active-server update only.
func (s *Store) PutOutbound(id string, outbound json.RawMessage) error {
	var obj map[string]json.RawMessage
	if json.Unmarshal(outbound, &obj) != nil || obj == nil {
		return invalid("The server settings are not valid.")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validID(id) || s.find(id) < 0 {
		return newError(ErrNotFound, "There is no such server.")
	}
	data := append(append([]byte(nil), bytes.TrimSpace(outbound)...), '\n')
	if err := s.fs.WriteFileAtomic(s.file(id), data, fileMode); err != nil {
		return fmt.Errorf("servers: store server: %w", err)
	}
	return nil
}

// Changed reports, per entry of list, whether it is new or its settings differ
// from the stored server of the same identity in subID: only those need the
// dry run. The lock is held only to copy the index; a file that cannot be read
// counts as changed.
func (s *Store) Changed(subID string, list []Parsed) []bool {
	s.mu.Lock()
	var mine []string
	for _, e := range s.idx.Servers {
		if subID != "" && e.Subscription == subID {
			mine = append(mine, e.ID)
		}
	}
	s.mu.Unlock()
	stored := map[string][]byte{}
	for _, id := range mine {
		b, err := s.fs.ReadFile(s.file(id))
		if err != nil {
			continue
		}
		b = bytes.TrimSpace(b)
		if key, ok := identity(b); ok {
			stored[key] = b
		}
	}
	out := make([]bool, len(list))
	for i, p := range list {
		key, ok := identity(p.Outbound)
		have, found := stored[key]
		out[i] = !ok || !found || !bytes.Equal(have, bytes.TrimSpace(p.Outbound))
	}
	return out
}

// plannedFile is one server file ApplySubscription writes.
type plannedFile struct {
	id       string
	data     []byte
	old      []byte // previous content of a replaced file; nil for a new one
	replaced bool
}

// ApplySubscription commits a refresh atomically (the matching table in
// API.md). checked are the servers that are unchanged or passed the dry run.
// A subscription deleted meanwhile is ErrNotFound and nothing changes. The
// active mark is never changed.
func (s *Store) ApplySubscription(subID string, checked []Parsed, u Update) (ApplyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	si := s.findSub(subID)
	if !validID(subID) || si < 0 {
		return ApplyResult{}, errNoSubscription()
	}
	var res ApplyResult
	counts := u.Counts

	// Identity of every stored server; this subscription's also with its bytes.
	type stored struct {
		pos  int
		data []byte
	}
	owner := map[string]string{}  // identity -> owning subscription id ("" manual)
	mine := map[string]stored{}   // identity -> this subscription's server
	mineByID := map[string]bool{} // this subscription's server ids
	for i, e := range s.idx.Servers {
		if e.Subscription == subID {
			mineByID[e.ID] = true
		}
		b, err := s.fs.ReadFile(s.file(e.ID))
		if err != nil {
			continue
		}
		b = bytes.TrimSpace(b)
		key, ok := identity(b)
		if !ok {
			continue
		}
		if e.Subscription == subID {
			if _, dup := mine[key]; !dup {
				mine[key] = stored{pos: i, data: b}
			}
			continue
		}
		if _, have := owner[key]; !have {
			owner[key] = e.Subscription
		}
	}

	// Plan: which stored servers stay, what is added or replaced.
	active := s.idx.Active
	activeMine := mineByID[active]
	limit := MaxSubscriptionServers
	if activeMine {
		// The active server keeps its place, from the response or as stale.
		limit--
	}
	var files []plannedFile
	kept := map[string]indexEntry{} // stored id -> its new entry
	var added []indexEntry
	seen := map[string]bool{}
	taken := map[string]bool{}
	used := map[string]bool{}
	for _, e := range s.idx.Servers {
		used[e.Name] = true
	}
	n := 0
	for _, p := range checked {
		key, ok := identity(p.Outbound)
		if !ok {
			counts.SkippedInvalid++
			continue
		}
		if seen[key] {
			counts.SkippedDuplicate++
			continue
		}
		seen[key] = true
		if _, other := owner[key]; other {
			counts.SkippedDuplicate++
			continue
		}
		st, found := mine[key]
		if !found || s.idx.Servers[st.pos].ID != active {
			if n >= limit {
				counts.Truncated++
				continue
			}
			n++
		}
		data := bytes.TrimSpace(p.Outbound)
		if found {
			e := s.idx.Servers[st.pos]
			e.Stale = false
			if p.Name != "" {
				e.Name = p.Name
			}
			e.Protocol, e.Host, e.Port, e.Engine = p.Protocol, p.Host, p.Port, p.Engine
			if bytes.Equal(st.data, data) {
				res.Unchanged++
			} else {
				res.Updated++
				files = append(files, plannedFile{id: e.ID, data: append(append([]byte(nil), data...), '\n'), old: st.data, replaced: true})
				if e.ID == active {
					res.ActiveChanged = true
				}
			}
			kept[e.ID] = e
			continue
		}
		id := s.freshID(taken)
		taken[id] = true
		name := p.Name
		if name == "" {
			name = nextName("Server", len(s.idx.Servers)+len(added)+1, used)
		}
		used[name] = true
		e := indexEntry{ID: id, Name: name, Protocol: p.Protocol, Host: p.Host, Port: p.Port, Engine: p.Engine,
			AddedAt: s.now().UTC().Truncate(time.Second), Subscription: subID}
		added = append(added, e)
		files = append(files, plannedFile{id: id, data: append(append([]byte(nil), data...), '\n')})
		res.Added++
	}

	// The new index: other owners untouched, this subscription's servers
	// kept, marked stale or removed, then the new ones.
	nextIdx := indexFile{Active: active, Servers: make([]indexEntry, 0, len(s.idx.Servers)+len(added))}
	var removed []string
	count := 0
	for _, e := range s.idx.Servers {
		if e.Subscription != subID {
			nextIdx.Servers = append(nextIdx.Servers, e)
			continue
		}
		if k, ok := kept[e.ID]; ok {
			nextIdx.Servers = append(nextIdx.Servers, k)
			count++
			continue
		}
		if e.ID == active {
			e.Stale = true
			nextIdx.Servers = append(nextIdx.Servers, e)
			res.StaleMarked++
			count++
			continue
		}
		removed = append(removed, e.ID)
		res.Removed++
	}
	nextIdx.Servers = append(nextIdx.Servers, added...)
	count += len(added)

	counts.Servers = count
	nextSubs := s.copySubs()
	se := &nextSubs.Subscriptions[si]
	at := u.At.UTC().Truncate(time.Second)
	se.LastAttemptAt, se.LastSuccessAt, se.LastError = at, at, ""
	se.IntervalHours = u.IntervalHours
	if u.Usage != nil {
		c := *u.Usage
		se.Usage = &c
	} else {
		se.Usage = nil
	}
	se.Title = ""
	if title := cleanName(u.Title); ValidName(title) {
		se.Title = title
		if !se.NameSet {
			se.Name = title
		}
	}
	se.Counts = counts
	res.Counts = counts

	// Write order: (1) server files, (2) subscriptions.json, (3) index.json,
	// (4) removal of old files. A failure at 1-3 undoes what was written.
	var written []plannedFile
	undo := func(subsWritten bool) {
		for _, f := range written {
			if f.replaced {
				_ = s.fs.WriteFileAtomic(s.file(f.id), append(append([]byte(nil), f.old...), '\n'), fileMode)
			} else {
				_ = s.fs.Remove(s.file(f.id))
			}
		}
		if subsWritten {
			_ = s.writeSubs(s.subs)
		}
	}
	for _, f := range files {
		if err := s.fs.WriteFileAtomic(s.file(f.id), f.data, fileMode); err != nil {
			undo(false)
			return ApplyResult{}, fmt.Errorf("servers: store server: %w", err)
		}
		written = append(written, f)
	}
	if err := s.writeSubs(nextSubs); err != nil {
		undo(false)
		return ApplyResult{}, fmt.Errorf("servers: store subscriptions: %w", err)
	}
	if err := s.writeIndex(nextIdx); err != nil {
		undo(true)
		return ApplyResult{}, fmt.Errorf("servers: store index: %w", err)
	}
	s.idx, s.subs = nextIdx, nextSubs
	for _, id := range removed {
		_ = s.fs.Remove(s.file(id)) // a failure leaves an orphan for the next New
	}
	return res, nil
}
