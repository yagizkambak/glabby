package gitlab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

func TestListSchedulesKeysOnly(t *testing.T) {
	raw, err := os.ReadFile("testdata/schedules.json")
	if err != nil {
		t.Fatal(err)
	}
	var gotQuery string
	c := serve(t, func() []byte { return raw }, func(_ *http.Request, b []byte) {
		var req gqlRequest
		_ = json.Unmarshal(b, &req)
		gotQuery = req.Query
	})

	schedules, err := c.ListSchedules(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotQuery, "value") {
		t.Fatalf("schedules query must never select variable values: %s", gotQuery)
	}
	if len(schedules) != 2 {
		t.Fatalf("len %d, want 2", len(schedules))
	}

	first := schedules[0]
	wantNext := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	if first.ID != 401 || first.Description != "Nightly build" || first.Cron != "0 3 * * *" ||
		first.CronTZ != "Europe/Istanbul" || first.Ref != "main" || !first.Active ||
		!first.NextRunAt.Equal(wantNext) || first.Owner != "aylin" {
		t.Fatalf("first schedule: %+v", first)
	}
	if first.Last == nil || first.Last.IID != 132 || first.Last.Status != model.StatusSuccess {
		t.Fatalf("last pipeline: %+v", first.Last)
	}
	if len(first.VariableKeys) != 2 || first.VariableKeys[0] != "DEPLOY_ENV" || first.VariableKeys[1] != "API_SECRET" {
		t.Fatalf("variable keys: %v", first.VariableKeys)
	}
	// GitLab GraphQL PipelineSchedule has no pipelines(first: 5) field (verified live), so History stays empty.
	if len(first.History) != 0 {
		t.Fatalf("history should be empty: %v", first.History)
	}

	second := schedules[1]
	if second.ID != 402 || second.Active || !second.NextRunAt.IsZero() || second.Last != nil || len(second.VariableKeys) != 0 {
		t.Fatalf("second schedule: %+v", second)
	}
}

func TestSchedulesNeverDecodeValues(t *testing.T) {
	const leaked = "top-secret-token-value-999"
	// Mock server deliberately injects a "value" field to ensure decoder structs ignore it.
	payload := []byte(`{
	  "data": {
	    "project": {
	      "pipelineSchedules": {
	        "nodes": [
	          {
	            "id": "gid://gitlab/Ci::PipelineSchedule/99",
	            "description": "Prod sync",
	            "cron": "0 * * * *",
	            "cronTimezone": "UTC",
	            "ref": "main",
	            "active": true,
	            "owner": { "username": "ops" },
	            "variables": {
	              "nodes": [
	                { "key": "PROD_KEY", "value": "` + leaked + `" }
	              ]
	            }
	          }
	        ]
	      }
	    }
	  }
	}`)

	var gotQuery string
	c := serve(t, func() []byte { return payload }, func(_ *http.Request, b []byte) {
		var req gqlRequest
		_ = json.Unmarshal(b, &req)
		gotQuery = req.Query
	})

	schedules, err := c.ListSchedules(context.Background(), testProject)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotQuery, "value") {
		t.Fatalf("query requests value field: %s", gotQuery)
	}
	if len(schedules) != 1 || len(schedules[0].VariableKeys) != 1 || schedules[0].VariableKeys[0] != "PROD_KEY" {
		t.Fatalf("schedules: %+v", schedules)
	}
	if strings.Contains(fmt.Sprintf("%#v", schedules), leaked) {
		t.Fatal("schedule model contains secret variable value")
	}
}
