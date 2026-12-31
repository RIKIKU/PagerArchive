package acceptance

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/catalog"
	"github.com/RIKIKU/PagerArchive/internal/server"
)

// TestA240AliasDryRun is A240's API half (R96e, R63): an alias add's or
// edit's dry run, what the PowerShell module's -WhatIf asks, says how many
// stored pages the change would delete and changes nothing; a change that
// covers none says 0; a refused one is refused as for real. The module's
// half (asking with the count, -Force, -WhatIf) is its Pester tests.
func TestA240AliasDryRun(t *testing.T) {
	e := dsSetup(t)
	if code, _ := e.setDontStore(e.admin, dsTemplate, true, true); code != http.StatusOK {
		t.Fatal(code)
	}
	for _, c := range []string{"0200005", "0100002"} {
		e.heard(c, firePage("EX0000951"))
		e.heard(c, firePage("EX0000952"))
	}
	tpl := e.templateID(dsTemplate)

	// Adding: the count, and no alias.
	add := catalog.AliasInput{Pattern: "0200005", Name: "Test pager five", TemplateID: &tpl, DryRun: true}
	var got server.AliasPreview
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/aliases", add, &got); code != http.StatusOK || got.PagesToDelete != 2 {
		t.Fatalf("adding, dry run: %d %s %+v, want 200 with 2", code, p.Error, got)
	}
	if e.count("SELECT count(*) FROM aliases WHERE pattern = '0200005'") != 0 {
		t.Fatal("a dry run added the alias")
	}
	if e.count("SELECT count(*) FROM alias_changes WHERE pattern_key = '0200005'") != 0 {
		t.Fatal("a dry run left history")
	}
	if n := e.onCapcode("0200005"); n != 2 {
		t.Fatalf("0200005 has %d pages after a dry run, want 2", n)
	}

	// Moving one onto the template: the count, and it stays where it was.
	id := e.aliasID("Station 2")
	move := catalog.AliasInput{Pattern: "0100002", Name: "Station 2", TemplateID: &tpl, DryRun: true}
	got = server.AliasPreview{}
	if code, p := e.admin.call(http.MethodPut, fmt.Sprintf("/api/v1/admin/aliases/%d", id), move, &got); code != http.StatusOK || got.PagesToDelete != 2 {
		t.Fatalf("moving, dry run: %d %s %+v, want 200 with 2", code, p.Error, got)
	}
	if e.count(fmt.Sprintf("SELECT count(*) FROM aliases WHERE id = %d AND template_id IS NOT DISTINCT FROM %d", id, tpl)) != 0 {
		t.Fatal("a dry run moved the alias")
	}
	if n := e.onCapcode("0100002"); n != 2 {
		t.Fatalf("0100002 has %d pages after a dry run, want 2", n)
	}
	if st := e.dsStatus(); st.Total != 0 {
		t.Fatalf("a dry run started the deletion: %+v", st)
	}

	// A change that covers no stored page: 0.
	none := catalog.AliasInput{Pattern: "0200009", Name: "Test pager nine", TemplateID: &tpl, DryRun: true}
	got = server.AliasPreview{PagesToDelete: -1}
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/aliases", none, &got); code != http.StatusOK || got.PagesToDelete != 0 {
		t.Fatalf("no pages, dry run: %d %s %+v, want 200 with 0", code, p.Error, got)
	}

	// Refused as for real: a capcode that already has an alias.
	dup := catalog.AliasInput{Pattern: "0200001", Name: "Another pager", TemplateID: &tpl, DryRun: true}
	if code, p := e.admin.call(http.MethodPost, "/api/v1/admin/aliases", dup, nil); code != http.StatusConflict || p.Code != "duplicate_alias" {
		t.Fatalf("duplicate, dry run: %d %s %s, want 409 duplicate_alias", code, p.Code, p.Error)
	}

	// For real, without confirming, it's still asked (A238).
	add.DryRun = false
	var refused server.ConfirmDelete
	if code := e.admin.answerJSON(http.MethodPost, "/api/v1/admin/aliases", add, &refused); code != http.StatusConflict || refused.Pages != 2 {
		t.Fatalf("for real: %d %+v, want 409 with 2", code, refused)
	}
	t.Log("A240: an alias's dry run says 2 pages to delete for an add and a move, 0 for one that covers none, and changes nothing")
}
