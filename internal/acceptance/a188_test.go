package acceptance

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/server"
)

// A188: a service account reads on its owner's behalf only while its
// owner is an active admin (R62a, ADR 0064). Deactivating its owner alone,
// or demoting them, stops it at once, its open stream included; reactivating
// or promoting them again lets it carry on.

// bearerStreamClosed opens a live connection with token and returns a
// channel that closes when the server ends it.
func (e *env) bearerStreamClosed(token string) <-chan struct{} {
	e.t.Helper()
	// Ended when the test ends, if the server hasn't ended it, so the test
	// server can close.
	ctx, cancel := context.WithCancel(e.ctx)
	e.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.url+"/api/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	before := e.srv.Hub.Len()
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		e.t.Fatalf("stream: %v %v", err, resp)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()
	for e.srv.Hub.Len() == before {
		time.Sleep(10 * time.Millisecond)
	}
	return done
}

func TestA188ServiceAccountFollowsItsOwner(t *testing.T) {
	e := setup(t)
	iss := newIssuer(t, "https://auth.example.test/application/o/pagerarchive-service/")
	e.useServiceAccounts(iss)
	e.mustPost("a", "1234567", "A188 MADE UP STRUCTURE FIRE", e.now)

	owner := e.inviteAndEnrol(e.admin, "a188-owner@example.com")
	setRole := func(role string) {
		t.Helper()
		if code, p := e.admin.call(http.MethodPut, fmt.Sprintf("/api/v1/admin/users/%d/role", owner.id), map[string]string{"role": role}, nil); code >= 300 {
			t.Fatalf("role %s: %d %+v", role, code, p)
		}
	}
	setRole("admin")
	sa, _, err := e.acc.CreateServiceAccount(e.ctx, "owner-bot", owner.email)
	if err != nil {
		t.Fatal(err)
	}
	tok := iss.saToken(t, e.subjectOf(sa.ID))
	reads := func() (int, server.Problem) {
		t.Helper()
		return e.bearerJSON(http.MethodGet, "/api/v1/admin/clients", tok, nil)
	}
	refused := func(when string) {
		t.Helper()
		if code, p := reads(); code != http.StatusUnauthorized || p.Code != server.CodeServiceOwner {
			t.Errorf("%s: %d %+v, want 401 %s", when, code, p, server.CodeServiceOwner)
		}
		if code, _ := e.bearerJSON(http.MethodGet, "/api/v1/messages", tok, nil); code != http.StatusUnauthorized {
			t.Errorf("%s: messages %d, want 401", when, code)
		}
	}
	if code, p := reads(); code != http.StatusOK {
		t.Fatalf("with an active admin owner: %d %+v", code, p)
	}

	// Its owner deactivated on their own (not their tree).
	closed := e.bearerStreamClosed(tok)
	if code, p := e.admin.call(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/deactivate", owner.id), server.DeactivateRequest{}, nil); code >= 300 {
		t.Fatalf("deactivate the owner: %d %+v", code, p)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("its open stream stayed open after its owner was deactivated")
	}
	refused("owner deactivated")
	if u, err := e.st.UserByID(e.ctx, sa.ID); err != nil || u.Status != "active" {
		t.Errorf("the service account itself: %v %+v (it's left as it was)", err, u.Status)
	}

	// Reactivated: it carries on.
	if code, p := e.admin.call(http.MethodPost, fmt.Sprintf("/api/v1/admin/users/%d/reactivate", owner.id), nil, nil); code >= 300 {
		t.Fatalf("reactivate the owner: %d %+v", code, p)
	}
	if code, p := reads(); code != http.StatusOK {
		t.Errorf("owner reactivated: %d %+v", code, p)
	}

	// Demoted to user: stopped, its stream too; promoted again: carries on.
	closed = e.bearerStreamClosed(tok)
	setRole("user")
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("its open stream stayed open after its owner was demoted")
	}
	refused("owner demoted")
	setRole("admin")
	if code, p := reads(); code != http.StatusOK {
		t.Errorf("owner promoted again: %d %+v", code, p)
	}

	// The refusal is logged by code, with no credential or token.
	if logs := e.logs.String(); !strings.Contains(logs, server.CodeServiceOwner) || strings.Contains(logs, tok) {
		t.Error("the refusal isn't logged by its code, or the token is in the log")
	}
}
