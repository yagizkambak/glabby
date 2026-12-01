package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func TestListMergeRequests(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}
	c := serve(t, func() []byte { return raw }, nil)

	page, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("len %d, want 2", len(page.Items))
	}
	if page.Next != "eyJ1cGRhdGVkX2F0IjoiMjAyNi0xMS0yOCAwOTozOTowMCJ9" {
		t.Fatalf("next %q", page.Next)
	}

	first := page.Items[0]
	wantUpdated := time.Date(2026, 11, 28, 9, 46, 13, 0, time.UTC)
	if first.IID != 52 || first.Title != "chore(cart): scaffold models and client stubs" ||
		first.Author != "aylin" || first.Source != "46-cart-scaffold" || first.Target != "main" ||
		first.Draft || first.ApprovalsGiven != 1 || first.ApprovalsNeeded != 2 ||
		first.MergeStatus != "mergeable" || first.UnresolvedThreads != 3 ||
		first.Additions != 410 || first.Deletions != 20 || first.Files != 9 ||
		!first.UpdatedAt.Equal(wantUpdated) {
		t.Fatalf("first MR: %+v", first)
	}
	if len(first.Labels) != 3 || first.Labels[0] != "agent::bot" || first.Labels[2] != "type::chore" {
		t.Fatalf("labels: %v", first.Labels)
	}
	if first.Pipeline == nil || first.Pipeline.IID != 132 || first.Pipeline.Status != model.StatusSuccess ||
		len(first.Pipeline.Stages) != 3 || first.Pipeline.Stages[1].Name != "test" {
		t.Fatalf("head pipeline: %+v", first.Pipeline)
	}

	second := page.Items[1]
	if second.IID != 51 || !second.Draft || second.Pipeline != nil || second.MergeStatus != "draft_status" {
		t.Fatalf("second MR: %+v", second)
	}
}

type mrFilterCase struct {
	name      string
	opt       ListMergeRequestsOptions
	wantState any
	wantFirst float64
	wantExtra map[string]any
	wantOmit  []string
}

func TestListMergeRequestsFilters(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}

	tests := []mrFilterCase{
		{
			name:      "defaults",
			opt:       ListMergeRequestsOptions{},
			wantFirst: 50,
			wantOmit:  []string{"state", "author", "reviewer", "labels", "search", "after"},
		},
		{
			name: "open normalizes to opened and sends all filters",
			opt: ListMergeRequestsOptions{
				State:    "open",
				Author:   "aylin",
				Reviewer: "alice",
				Label:    "area::gitlab",
				Search:   "scaffold",
				First:    25,
				After:    "cursor-1",
			},
			wantState: "opened",
			wantFirst: 25,
			wantExtra: map[string]any{
				"author":   "aylin",
				"reviewer": "alice",
				"search":   "scaffold",
				"after":    "cursor-1",
			},
		},
		{
			name:      "merged state passes through lowercase",
			opt:       ListMergeRequestsOptions{State: "MERGED"},
			wantState: "merged",
			wantFirst: 50,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			c := serve(t, func() []byte { return raw }, func(_ *http.Request, b []byte) {
				_ = json.Unmarshal(b, &got)
			})
			if _, err := c.ListMergeRequests(context.Background(), testProject, tc.opt); err != nil {
				t.Fatal(err)
			}
			vars, _ := got["variables"].(map[string]any)
			checkMRFilterVars(t, vars, tc)
		})
	}
}

func checkMRFilterVars(t *testing.T, vars map[string]any, tc mrFilterCase) {
	t.Helper()
	if vars["p"] != testProject || vars["first"] != tc.wantFirst {
		t.Fatalf("vars: %v", vars)
	}
	if tc.wantState != nil && vars["state"] != tc.wantState {
		t.Fatalf("state=%v, want %v", vars["state"], tc.wantState)
	}
	for k, want := range tc.wantExtra {
		if vars[k] != want {
			t.Fatalf("var %s=%v, want %v", k, vars[k], want)
		}
	}
	if tc.opt.Label != "" {
		labels, ok := vars["labels"].([]any)
		if !ok || len(labels) != 1 || labels[0] != tc.opt.Label {
			t.Fatalf("labels=%v, want [%s]", vars["labels"], tc.opt.Label)
		}
	}
	for _, k := range tc.wantOmit {
		if _, exists := vars[k]; exists {
			t.Fatalf("var %s should be omitted: %v", k, vars)
		}
	}
}

func TestMRUnresolvedThreads(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}
	page, err := serve(t, func() []byte { return raw }, nil).ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := page.Items[0].UnresolvedThreads; got != 3 {
		t.Fatalf("unresolved = %d, want 5 resolvable - 2 resolved", got)
	}
	if got := page.Items[1].UnresolvedThreads; got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
}

func TestMRApprovedByMe(t *testing.T) {
	raw, err := os.ReadFile("testdata/mergerequests.json")
	if err != nil {
		t.Fatal(err)
	}
	page, err := serve(t, func() []byte { return raw }, nil).ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	first := page.Items[0]
	if !first.ApprovedByMe || len(first.ApprovedBy) != 1 || first.ApprovedBy[0] != "alice" {
		t.Fatalf("approvals: me=%v by=%v", first.ApprovedByMe, first.ApprovedBy)
	}
	if page.Items[1].ApprovedByMe {
		t.Fatal("second MR must not be approved by me")
	}
	if !first.SquashOnMerge || first.SquashReadOnly || !first.ForceRemoveSourceBranch || !first.RemoveSourceBranch {
		t.Fatalf("merge defaults: %+v", first)
	}
}

func TestMRWriteErrorsAreReadable(t *testing.T) {
	approve := actionClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	if err := approve.ApproveMergeRequest(context.Background(), testProject, 1); err == nil || err.Error() != "already approved or not eligible" {
		t.Fatalf("approve err = %v", err)
	}
	if err := approve.UnapproveMergeRequest(context.Background(), testProject, 1); err == nil || err.Error() == "not approved" {
		t.Fatalf("unapprove 401 must keep its own error, got %v", err)
	}
	unapprove := actionClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	if err := unapprove.UnapproveMergeRequest(context.Background(), testProject, 1); err == nil || err.Error() != "not approved" {
		t.Fatalf("unapprove err = %v", err)
	}
}

const mrWithoutApprovalsRequired = `{"data":{"project":{"mergeRequests":{"nodes":[{
	"iid":"10","title":"CE MR","draft":false,
	"sourceBranch":"feat","targetBranch":"main",
	"approvedBy":{"count":2,"nodes":[{"username":"alice"},{"username":"bob"}]},
	"detailedMergeStatus":"MERGEABLE",
	"updatedAt":"2026-11-28T09:46:13Z","webUrl":"https://gitlab.example/mr/10"
}],"pageInfo":{"endCursor":"","hasNextPage":false}}}}}`

const mrWithExplicitZeroApprovals = `{"data":{"project":{"mergeRequests":{"nodes":[{
	"iid":"11","title":"EE zero MR","draft":false,
	"sourceBranch":"feat","targetBranch":"main",
	"approvalsRequired":0,
	"approvedBy":{"count":2,"nodes":[{"username":"alice"},{"username":"bob"}]},
	"detailedMergeStatus":"MERGEABLE",
	"updatedAt":"2026-11-28T09:46:13Z","webUrl":"https://gitlab.example/mr/11"
}],"pageInfo":{"endCursor":"","hasNextPage":false}}}}}`

// listOneMRWithSchema lists MRs against a schema introspection reply and returns
// the single item plus the GraphQL query that was sent.
func listOneMRWithSchema(t *testing.T, schema, mr string) (model.MergeRequest, string) {
	t.Helper()
	c, query := serveMRWithSchema(t, schema, mr)
	page, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("len = %d, want 1", len(page.Items))
	}
	return page.Items[0], *query
}

func TestMRAbsentApprovalsRequiredGivesMinusOne(t *testing.T) {
	schema := `{"data":{"__type":{"fields":[{"name":"iid"},{"name":"title"},{"name":"approvedBy"},{"name":"detailedMergeStatus"}]}}}`
	got, query := listOneMRWithSchema(t, schema, mrWithoutApprovalsRequired)
	if strings.Contains(query, "approvalsRequired") {
		t.Fatalf("query unexpectedly selected approvalsRequired:\n%s", query)
	}
	if got.ApprovalsGiven != 2 || got.ApprovalsNeeded != -1 {
		t.Fatalf("approvals = %d/%d, want 2/-1", got.ApprovalsGiven, got.ApprovalsNeeded)
	}
}

func TestMRPresentApprovalsRequiredZeroGivesZero(t *testing.T) {
	schema := `{"data":{"__type":{"fields":[{"name":"iid"},{"name":"title"},{"name":"approvalsRequired"},{"name":"approvedBy"},{"name":"detailedMergeStatus"}]}}}`
	got, query := listOneMRWithSchema(t, schema, mrWithExplicitZeroApprovals)
	if !strings.Contains(query, "approvalsRequired") {
		t.Fatalf("query missed approvalsRequired:\n%s", query)
	}
	if got.ApprovalsGiven != 2 || got.ApprovalsNeeded != 0 {
		t.Fatalf("approvals = %d/%d, want 2/0", got.ApprovalsGiven, got.ApprovalsNeeded)
	}
}

func TestMRAbsentMergeStatus(t *testing.T) {
	mrNoStatus := `{"data":{"project":{"mergeRequests":{"nodes":[{
		"iid":"12","title":"Old server MR","draft":false,
		"sourceBranch":"feat","targetBranch":"main",
		"approvedBy":{"count":1,"nodes":[{"username":"alice"}]},
		"updatedAt":"2026-11-28T09:46:13Z","webUrl":"https://gitlab.example/mr/12"
	}],"pageInfo":{"endCursor":"","hasNextPage":false}}}}}`

	mrStatusInPayload := `{"data":{"project":{"mergeRequests":{"nodes":[{
		"iid":"13","title":"Unselected status ignored","draft":false,
		"sourceBranch":"feat","targetBranch":"main",
		"detailedMergeStatus":"MERGEABLE",
		"updatedAt":"2026-11-28T09:46:13Z","webUrl":"https://gitlab.example/mr/13"
	}],"pageInfo":{"endCursor":"","hasNextPage":false}}}}}`

	schemaWithoutStatus := `{"data":{"__type":{"fields":[{"name":"iid"},{"name":"title"},{"name":"approvedBy"}]}}}`

	t.Run("absent from schema: query skips the field (regression guard)", func(t *testing.T) {
		c, query := serveMRWithSchema(t, schemaWithoutStatus, mrNoStatus)
		page, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(*query, "detailedMergeStatus") {
			t.Fatalf("query unexpectedly selected detailedMergeStatus:\n%s", *query)
		}
		if len(page.Items) != 1 || page.Items[0].MergeStatus != "" {
			t.Fatalf("MergeStatus = %q, want empty", page.Items[0].MergeStatus)
		}
	})

	t.Run("unselected detailedMergeStatus is decoded as empty even if payload has a value", func(t *testing.T) {
		c, _ := serveMRWithSchema(t, schemaWithoutStatus, mrStatusInPayload)
		page, err := c.ListMergeRequests(context.Background(), testProject, ListMergeRequestsOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 || page.Items[0].MergeStatus != "" {
			t.Fatalf("MergeStatus = %q, want empty when field was not selected", page.Items[0].MergeStatus)
		}
	})
}
