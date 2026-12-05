package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
	"github.com/rwbaskette/taskflow/internal/telemetry"
)

const maxBatchLineBytes = 1 << 20

// batchMaxLines limits the number of input lines per invocation.
var batchMaxLines = 100000

var batchCmd = &cobra.Command{
	Use:   "batch",
	Short: "Run JSON-lines operations from stdin",
	Long: `Read one JSON object per line from stdin and run each operation in order.

Each line is {"op":"<name>","doc":{...}}. The allowed ops are add, update,
start, touch, complete, block, unblock, delete, restore, list, log-add,
log-search, and log-tail. doc is optional for list, log-search, and log-tail.

Every non-blank input line produces exactly one compact JSON output line, in
input order. Success documents carry "line"; failures carry "status":"error",
"line", and the usual error fields, and processing continues. Blank lines
produce no output. A line longer than 1 MiB produces one error response.

Exit code: 0 when every line succeeded, 1 when any line failed, 2 for an
anchor failure or a stdin-open failure. batch is always JSON and records one
telemetry row named batch.`,
	Example: `  printf '%s\n' \
    '{"op":"start","doc":{"id":"1","actor":"agent:a"}}' \
    '{"op":"log-add","doc":{"actor":"agent:a","content":"claimed task 1","task_id":"1"}}' \
    | taskflow batch`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		runBatch(os.Stdin)
	},
}

// batchLine is one parsed input line.
type batchLine struct {
	op  string
	doc map[string]interface{}
}

// runBatch processes JSON lines and exits with 0, 1, or 2.
func runBatch(input io.Reader) {
	database := openDB()
	defer database.Close()

	failed := false
	reader := bufio.NewReader(input)
	lineNumber := 0

	for {
		raw, readErr := reader.ReadString('\n')
		if len(raw) == 0 && readErr != nil {
			break
		}
		lineNumber++
		if lineNumber > batchMaxLines {
			failed = true
			emitBatchValue(batchErrorDocument(lineNumber, "", nil, "INVALID_ARGUMENT",
				"batch line limit exceeded"))
			break
		}

		line := strings.TrimSuffix(raw, "\n")
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			if readErr != nil {
				break
			}
			continue
		}

		if len(line) > maxBatchLineBytes {
			failed = true
			emitBatchValue(batchErrorDocument(lineNumber, "", nil, "INVALID_ARGUMENT",
				fmt.Sprintf("Line %d exceeds the 1 MiB limit", lineNumber)))
			if readErr != nil {
				break
			}
			continue
		}

		parsed, err := parseBatchLine(line)
		if err != nil {
			failed = true
			emitBatchValue(batchErrorDocument(lineNumber, "", err, "", ""))
			if readErr != nil {
				break
			}
			continue
		}

		result, err := service.Dispatch(database, parsed.op, parsed.doc)
		if err != nil {
			failed = true
			emitBatchValue(batchErrorDocument(lineNumber, parsed.op, err, "", ""))
			if readErr != nil {
				break
			}
			continue
		}

		if err := emitBatchSuccess(lineNumber, result); err != nil {
			failed = true
			emitBatchValue(batchErrorDocument(lineNumber, parsed.op, err, "", ""))
		}

		if readErr != nil {
			break
		}
	}

	errorCode := ""
	if failed {
		errorCode = "PARTIAL_FAILURE"
	}
	telemetry.Record(database.Path(), "batch", !failed, errorCode, telemetry.Client())

	if failed {
		os.Exit(1)
	}
	os.Exit(0)
}

// parseBatchLine validates the line framing and returns the op and document.
func parseBatchLine(line string) (*batchLine, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, clierr.InvalidParamErrorf("line", nil, "Invalid JSON: %v", err)
	}

	opValue, exists := raw["op"]
	if !exists {
		return nil, clierr.MissingArgumentError("op", "each batch line must carry an op")
	}
	op, ok := opValue.(string)
	if !ok || op == "" {
		return nil, clierr.InvalidParamErrorf("op", opValue, "The 'op' field must be a non-empty string.")
	}

	doc := map[string]interface{}{}
	if docValue, exists := raw["doc"]; exists {
		typed, ok := docValue.(map[string]interface{})
		if !ok {
			return nil, clierr.InvalidParamErrorf("doc", docValue, "The 'doc' field must be a JSON object.")
		}
		doc = typed
	}

	switch op {
	case "list", "log-search", "log-tail":
	default:
		if _, exists := raw["doc"]; !exists {
			return nil, clierr.MissingArgumentError("doc", "this operation requires a doc object")
		}
	}

	return &batchLine{op: op, doc: doc}, nil
}

// emitBatchSuccess adds the line number to the typed document and prints it.
func emitBatchSuccess(lineNumber int, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var document map[string]interface{}
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	document["line"] = lineNumber
	return emitBatchValue(document)
}

// emitBatchValue prints one compact JSON line.
func emitBatchValue(document map[string]interface{}) error {
	data, err := json.Marshal(document)
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

// batchErrorDocument builds the per-line failure document.
func batchErrorDocument(lineNumber int, op string, err error, errorCode, message string) map[string]interface{} {
	document := map[string]interface{}{
		"status": "error",
		"line":   lineNumber,
	}
	if op != "" {
		document["operation"] = op
	}

	var cliErr *clierr.CLIError
	if errors.As(err, &cliErr) {
		document["error_code"] = string(cliErr.Code)
		document["message"] = cliErr.Message
		if cliErr.Task != nil {
			document["task"] = cliErr.Task
		}
		if cliErr.Conflict != nil {
			document["conflict"] = cliErr.Conflict
		}
		if len(cliErr.MissingParams) > 0 {
			document["missing_parameters"] = cliErr.MissingParams
		}
		if len(cliErr.InvalidParams) > 0 {
			document["invalid_parameters"] = cliErr.InvalidParams
		}
		return document
	}

	if errorCode == "" {
		errorCode = "UNEXPECTED_ERROR"
	}
	if message == "" && err != nil {
		message = err.Error()
	}
	document["error_code"] = errorCode
	document["message"] = message
	return document
}

func init() {
	rootCmd.AddCommand(batchCmd)
}
