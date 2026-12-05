package integration

import (
	"testing"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

// TestBatchDispatchIntegration runs every allowed batch operation through
// service.Dispatch and checks the returned document types.
func TestBatchDispatchIntegration(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	dispatch := func(op string, doc map[string]interface{}) any {
		t.Helper()
		result, err := service.Dispatch(cfg.DB, op, doc)
		if err != nil {
			t.Fatalf("dispatch %s: %v", op, err)
		}
		return result
	}

	// add
	result := dispatch("add", map[string]interface{}{
		"id": "d-1", "title": "Dispatch one", "description": "d", "milestone": "m1", "sprint": "s1",
	})
	addEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || addEnvelope.Operation != "add" || addEnvelope.Task.ID != "d-1" {
		t.Fatalf("add document = %#v", result)
	}

	// update
	result = dispatch("update", map[string]interface{}{"id": "d-1", "title": "Updated"})
	updateEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || updateEnvelope.Task.Title != "Updated" {
		t.Fatalf("update document = %#v", result)
	}

	// start
	result = dispatch("start", map[string]interface{}{"id": "d-1", "actor": "agent:a"})
	startEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || startEnvelope.Task.LeaseUntil == "" || startEnvelope.Task.Actor != "agent:a" {
		t.Fatalf("start document = %#v", result)
	}

	// touch
	result = dispatch("touch", map[string]interface{}{"id": "d-1", "actor": "agent:a"})
	if _, ok := result.(*service.TaskEnvelope); !ok {
		t.Fatalf("touch document = %#v", result)
	}

	// complete
	result = dispatch("complete", map[string]interface{}{"id": "d-1"})
	completeEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || completeEnvelope.Task.Status != "done" {
		t.Fatalf("complete document = %#v", result)
	}

	// block and unblock on a second task
	dispatch("add", map[string]interface{}{"id": "d-2", "title": "Blocked", "description": "d"})
	result = dispatch("block", map[string]interface{}{"id": "d-2", "reason": "waiting"})
	blockEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || blockEnvelope.Task.Status != "blocked" {
		t.Fatalf("block document = %#v", result)
	}
	result = dispatch("unblock", map[string]interface{}{"id": "d-2"})
	unblockEnvelope, ok := result.(*service.TaskEnvelope)
	if !ok || unblockEnvelope.Task.Status != "todo" {
		t.Fatalf("unblock document = %#v", result)
	}

	// delete and restore on a third task
	dispatch("add", map[string]interface{}{"id": "d-3", "title": "Deleted", "description": "d"})
	result = dispatch("delete", map[string]interface{}{"id": "d-3"})
	deleteEnvelope, ok := result.(*service.DeleteEnvelope)
	if !ok || deleteEnvelope.ID != "d-3" || deleteEnvelope.DeletedOn == "" {
		t.Fatalf("delete document = %#v", result)
	}
	result = dispatch("restore", map[string]interface{}{"id": "d-3"})
	if _, ok := result.(*service.TaskEnvelope); !ok {
		t.Fatalf("restore document = %#v", result)
	}

	// list
	result = dispatch("list", map[string]interface{}{"status": []interface{}{"done", "todo"}})
	listResult, ok := result.(*service.ListTaskResult)
	if !ok || listResult.Total < 2 {
		t.Fatalf("list document = %#v", result)
	}

	// log-add, log-search, log-tail
	result = dispatch("log-add", map[string]interface{}{
		"actor": "agent:a", "content": "dispatch log entry", "task_id": "d-1",
	})
	if result == nil {
		t.Fatal("log-add returned nil")
	}

	result = dispatch("log-search", map[string]interface{}{"query": "dispatch"})
	searchResult, ok := result.(*service.LogSearchOutput)
	if !ok || searchResult.Total < 1 {
		t.Fatalf("log-search document = %#v", result)
	}

	result = dispatch("log-tail", map[string]interface{}{"task_id": "d-1"})
	tailResult, ok := result.(*service.LogTailOutput)
	if !ok || tailResult.Count < 1 {
		t.Fatalf("log-tail document = %#v", result)
	}

	// unknown op is an INVALID_ARGUMENT per-line error.
	_, err := service.Dispatch(cfg.DB, "bogus", map[string]interface{}{})
	if err == nil {
		t.Fatal("expected an error for an unknown op")
	}
	var cliErr *clierr.CLIError
	if !isCLIError(err, &cliErr) || cliErr.Code != clierr.ErrInvalidArgument {
		t.Fatalf("unknown op error = %v", err)
	}
}

// isCLIError is a tiny local assertion helper for the type check above.
func isCLIError(err error, target **clierr.CLIError) bool {
	cliErr, ok := err.(*clierr.CLIError)
	if ok {
		*target = cliErr
	}
	return ok
}
