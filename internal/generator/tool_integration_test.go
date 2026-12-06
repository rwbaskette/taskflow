//go:build integration

package generator_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/generator"
	"github.com/rwbaskette/taskflow/internal/version"
)

// sharedDir is created once by TestMain. It contains node_modules after
// npm install runs, so any .mjs file written into a subdir can import
// @opencode/plugin via node's upward module resolution.
var sharedDir string

// testBinary is the taskflow binary built once by TestMain from the repo
// sources; execution tests point the generated plugin at it through plugin
// options.
var testBinary string

// fakeBinary is a tiny stand-in binary built once by TestMain; the
// version-gate tests drive it through the FAKE_* environment variables.
var fakeBinary string

// fakeBinarySource is the single-file, stdlib-only source of the fake
// taskflow binary. Behavior is driven entirely by the environment it
// inherits:
//
//   - FAKE_VERSION: output for the "version" subcommand (default
//     "taskflow version 1.0.0")
//   - FAKE_SLEEP_MS: sleep this many milliseconds before answering any
//     non-version subcommand (cancellation tests)
//   - FAKE_LOG: append one line per invocation (the subcommand) to this file
//
// Non-version subcommands print the same JSON shape the real CLI's list
// command prints (tasks/total/limit/offset/has_more).
const fakeBinarySource = `package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	sub := ""
	if len(os.Args) > 1 {
		sub = os.Args[1]
	}
	if logPath := os.Getenv("FAKE_LOG"); logPath != "" {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(f, sub)
			f.Close()
		}
	}
	if sub == "version" {
		version := os.Getenv("FAKE_VERSION")
		if version == "" {
			version = "taskflow version 1.0.0"
		}
		fmt.Println(version)
		return
	}
	if ms := os.Getenv("FAKE_SLEEP_MS"); ms != "" {
		if n, err := strconv.Atoi(ms); err == nil && n > 0 {
			time.Sleep(time.Duration(n) * time.Millisecond)
		}
	}
	fmt.Println("{\"tasks\":[],\"total\":0,\"limit\":10,\"offset\":0,\"has_more\":false}")
}
`

func TestMain(m *testing.M) {
	for _, bin := range []string{"node", "npm", "go"} {
		if _, err := exec.LookPath(bin); err != nil {
			fmt.Fprintf(os.Stderr, "integration tests require %s in PATH\n", bin)
			os.Exit(1)
		}
	}

	dir, err := os.MkdirTemp("", "taskflow-integration-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(dir)

	pkgJSON := `{"dependencies":{"@opencode/plugin":"2.0.26"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "write package.json: %v\n", err)
		os.Exit(1)
	}

	// --legacy-peer-deps: the package's solid-js/@opentui/* peers are not
	// needed for tool registration and some are heavy or native.
	install := exec.Command("npm", "install", "--silent", "--legacy-peer-deps")
	install.Dir = dir
	if out, err := install.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "npm install failed: %v\n%s\n", err, out)
		os.Exit(1)
	}

	// Build the real taskflow binary once from the repo root (the directory
	// of the go.mod file) so execution tests can drive the generated plugin
	// against genuine CLI runs.
	modOut, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "go env GOMOD: %v\n%s\n", err, modOut)
		os.Exit(1)
	}
	repoRoot := filepath.Dir(strings.TrimSpace(string(modOut)))
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	testBinary = filepath.Join(dir, "taskflow-test"+ext)
	build := exec.Command("go", "build", "-C", repoRoot, "-o", testBinary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build failed: %v\n%s\n", err, out)
		os.Exit(1)
	}

	// Build the fake taskflow binary for the version-gate tests. The
	// single-file, stdlib-only source builds outside the module.
	fakeSource := filepath.Join(dir, "fake-tf-main.go")
	if err := os.WriteFile(fakeSource, []byte(fakeBinarySource), 0600); err != nil {
		fmt.Fprintf(os.Stderr, "write fake-tf-main.go: %v\n", err)
		os.Exit(1)
	}
	fakeBinary = filepath.Join(dir, "fake-tf"+ext)
	buildFake := exec.Command("go", "build", "-o", fakeBinary, fakeSource)
	buildFake.Dir = dir
	if out, err := buildFake.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "fake binary build failed: %v\n%s\n", err, out)
		os.Exit(1)
	}

	sharedDir = dir
	os.Exit(m.Run())
}

// testDir creates a subdirectory inside sharedDir for a single test. Because
// it lives under sharedDir, node's ESM resolver walks up and finds
// sharedDir/node_modules automatically. Cleanup is registered via t.Cleanup.
func testDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(sharedDir, "test-*")
	if err != nil {
		t.Fatalf("create test dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// writePlugin generates the plugin source into dir/plugin.mjs and returns its
// path. The plugin file itself carries no test driver; drivers are written as
// separate .mjs files next to it and import the default export.
func writePlugin(t *testing.T, dir string, opts *generator.ToolWrapperOptions) {
	t.Helper()
	src, err := generator.GenerateToolWrapper(opts)
	if err != nil {
		t.Fatalf("GenerateToolWrapper: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.mjs"), []byte(src), 0600); err != nil {
		t.Fatalf("write plugin.mjs: %v", err)
	}
}

// runNode runs a .mjs file with node (cwd set to its directory so the ESM
// resolver finds sharedDir/node_modules) and returns stdout, failing the test
// on a non-zero exit with the captured stderr.
func runNode(t *testing.T, mjsPath string) string {
	t.Helper()
	cmd := exec.Command("node", mjsPath)
	cmd.Dir = filepath.Dir(mjsPath)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			t.Fatalf("node exited non-zero:\n%s", exitErr.Stderr)
		}
		t.Fatalf("node: %v", err)
	}
	return string(out)
}

// runNodeExpectFailure runs a .mjs file that is expected to exit non-zero and
// returns the captured stderr.
func runNodeExpectFailure(t *testing.T, mjsPath string) string {
	t.Helper()
	cmd := exec.Command("node", mjsPath)
	cmd.Dir = filepath.Dir(mjsPath)
	out, err := cmd.Output()
	if err == nil {
		t.Fatalf("node exited zero, expected a failure; stdout:\n%s", out)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("node: %v", err)
	}
	return string(exitErr.Stderr)
}

// ── introspection ────────────────────────────────────────────────────────────

const introspectDriver = `
import plugin from "./plugin.mjs";

const namespaces = [];
const added = [];
const editor = {
  namespace: (ns) => { namespaces.push(ns); },
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const ctx = {
  options: {},
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session: { get: async () => { throw new Error("unused in introspection"); } },
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);
console.log(JSON.stringify({
  namespaces,
  tools: added.map((tool) => {
    const props = tool.input && tool.input.properties ? tool.input.properties : {};
    const properties = {};
    for (const [argName, prop] of Object.entries(props)) {
      const shape = { type: prop.type };
      if (prop.enum) shape.enum = prop.enum;
      if (typeof prop.minimum === "number") shape.minimum = prop.minimum;
      properties[argName] = shape;
    }
    return {
      name: "taskflow_" + tool.name,
      description: tool.description,
      namespace: tool.options && tool.options.namespace,
      properties,
      required: (tool.input && tool.input.required) || [],
    };
  }),
}));
`

// argShape mirrors one serialized property: its JSON Schema type, enum values
// when present, and minimum when present.
type argShape struct {
	Type    string   `json:"type"`
	Enum    []string `json:"enum"`
	Minimum *float64 `json:"minimum"`
}

// toolShape mirrors one serialized tool registration.
type toolShape struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Namespace   string              `json:"namespace"`
	Properties  map[string]argShape `json:"properties"`
	Required    []string            `json:"required"`
}

// namespaceShape mirrors one editor.namespace registration.
type namespaceShape struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// pluginIntrospection is the parsed introspection output.
type pluginIntrospection struct {
	Namespaces []namespaceShape `json:"namespaces"`
	Tools      []toolShape      `json:"tools"`
}

// toolMap indexes the introspection by effective tool name.
func toolMap(t *testing.T, intro pluginIntrospection) map[string]toolShape {
	t.Helper()
	m := make(map[string]toolShape, len(intro.Tools))
	for _, tool := range intro.Tools {
		if _, dup := m[tool.Name]; dup {
			t.Errorf("duplicate tool name %q", tool.Name)
		}
		m[tool.Name] = tool
	}
	return m
}

// runGeneratedPlugin generates the plugin into dir, runs the introspection
// driver against it in node, and returns the parsed registration shapes.
func runGeneratedPlugin(t *testing.T, dir string, opts *generator.ToolWrapperOptions) pluginIntrospection {
	t.Helper()
	writePlugin(t, dir, opts)
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(introspectDriver), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	out := runNode(t, driverPath)
	var intro pluginIntrospection
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &intro); err != nil {
		t.Fatalf("parse node output: %v\nraw: %s", err, out)
	}
	return intro
}

// ── introspection tests ──────────────────────────────────────────────────────

func TestPluginLoadsInNode(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	if len(intro.Tools) == 0 {
		t.Fatal("expected at least one registered tool, got none")
	}
}

func TestPluginRegistersAllTools(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())

	want := []string{
		"taskflow_add", "taskflow_update", "taskflow_start", "taskflow_touch",
		"taskflow_complete", "taskflow_block", "taskflow_unblock", "taskflow_delete",
		"taskflow_restore", "taskflow_list", "taskflow_reset_timedout",
		"taskflow_stats", "taskflow_doctor", "taskflow_log_add",
		"taskflow_log_search", "taskflow_log_tail",
	}
	if len(intro.Tools) != len(want) {
		t.Errorf("registered %d tools, want %d", len(intro.Tools), len(want))
	}
	shapes := toolMap(t, intro)
	for _, name := range want {
		if _, ok := shapes[name]; !ok {
			t.Errorf("missing tool %q", name)
		}
	}
}

func TestPluginNamespaceRegistered(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())

	if len(intro.Namespaces) != 1 {
		t.Fatalf("namespace registrations = %d, want 1", len(intro.Namespaces))
	}
	ns := intro.Namespaces[0]
	if ns.Name != "taskflow" {
		t.Errorf("namespace name = %q, want taskflow", ns.Name)
	}
	if !strings.Contains(ns.Description, "Taskflow task management backed by the taskflow CLI") {
		t.Errorf("namespace description %q missing intro text", ns.Description)
	}

	// Every tool must carry the namespace option so its effective name is
	// taskflow_<name>.
	shapes := toolMap(t, intro)
	for name, shape := range shapes {
		if shape.Namespace != "taskflow" {
			t.Errorf("tool %q namespace option = %q, want taskflow", name, shape.Namespace)
		}
	}
}

func TestPluginDescriptions(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	cases := []struct {
		tool string
		want string
	}{
		{"taskflow_add", "Add a task to the project"},
		{"taskflow_update", "Update a task"},
		{"taskflow_start", "Claim a todo task atomically"},
		{"taskflow_touch", "Extend the lease on an in-progress task"},
		{"taskflow_complete", "Mark a task as done"},
		{"taskflow_block", "Block a task with a reason"},
		{"taskflow_unblock", "Unblock a task"},
		{"taskflow_delete", "Soft delete a task"},
		{"taskflow_restore", "Restore a soft-deleted task"},
		{"taskflow_list", "List tasks with optional filters"},
		{"taskflow_reset_timedout", "Reset timed out tasks"},
		{"taskflow_stats", "Show task, log, database, and usage counts"},
		{"taskflow_doctor", "Check anchor, database integrity"},
		{"taskflow_log_add", "Append one process fact"},
		{"taskflow_log_search", "Results are excerpts, capped at 100"},
		{"taskflow_log_tail", "capped at 100 and newest first"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			s, ok := shapes[tc.tool]
			if !ok {
				t.Fatalf("tool %q not found", tc.tool)
			}
			if !strings.Contains(s.Description, tc.want) {
				t.Errorf("description %q does not contain %q", s.Description, tc.want)
			}
		})
	}
}

func TestPluginArgTypes(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	cases := []struct {
		tool    string
		arg     string
		wantTyp string
	}{
		{"taskflow_add", "id", "string"},
		{"taskflow_add", "title", "string"},
		{"taskflow_add", "description", "string"},
		{"taskflow_add", "milestone", "string"},
		{"taskflow_add", "sprint", "string"},
		{"taskflow_add", "actor", "string"},
		{"taskflow_update", "id", "string"},
		{"taskflow_update", "expected_version", "number"},
		{"taskflow_block", "id", "string"},
		{"taskflow_block", "reason", "string"},
		{"taskflow_complete", "id", "string"},
		{"taskflow_delete", "id", "string"},
		{"taskflow_restore", "id", "string"},
		{"taskflow_start", "id", "string"},
		{"taskflow_start", "actor", "string"},
		{"taskflow_touch", "id", "string"},
		{"taskflow_list", "milestone", "string"},
		{"taskflow_list", "sprint", "string"},
		{"taskflow_list", "actor", "string"},
		{"taskflow_list", "sort_by", "string"},
		{"taskflow_list", "status", "array"},
		{"taskflow_list", "limit", "number"},
		{"taskflow_list", "offset", "number"},
		{"taskflow_reset_timedout", "minutes", "number"},
		{"taskflow_unblock", "id", "string"},
		{"taskflow_unblock", "description", "string"},
		{"taskflow_log_add", "actor", "string"},
		{"taskflow_log_add", "content", "string"},
		{"taskflow_log_add", "category", "string"},
		{"taskflow_log_add", "task_id", "string"},
		{"taskflow_log_search", "query", "string"},
		{"taskflow_log_search", "category", "string"},
		{"taskflow_log_search", "task_id", "string"},
		{"taskflow_log_search", "actor", "string"},
		{"taskflow_log_search", "since", "string"},
		{"taskflow_log_search", "until", "string"},
		{"taskflow_log_search", "limit", "number"},
		{"taskflow_log_search", "offset", "number"},
		{"taskflow_log_tail", "limit", "number"},
		{"taskflow_log_tail", "category", "string"},
		{"taskflow_log_tail", "task_id", "string"},
		{"taskflow_log_tail", "actor", "string"},
		{"taskflow_log_tail", "since", "string"},
		{"taskflow_log_tail", "until", "string"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s.%s", tc.tool, tc.arg), func(t *testing.T) {
			s, ok := shapes[tc.tool]
			if !ok {
				t.Fatalf("tool %q not found", tc.tool)
			}
			got, ok := s.Properties[tc.arg]
			if !ok {
				t.Fatalf("arg %q not found in tool %q (have: %v)", tc.arg, tc.tool, s.Properties)
			}
			if got.Type != tc.wantTyp {
				t.Errorf("arg %q type = %q, want %q", tc.arg, got.Type, tc.wantTyp)
			}
		})
	}
}

func TestPluginArgCounts(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	cases := []struct {
		tool      string
		wantCount int
	}{
		{"taskflow_add", 6},            // id, title, description, milestone, sprint, actor
		{"taskflow_update", 8},         // id plus 7 optional fields
		{"taskflow_start", 4},          // id, actor, lease_minutes, expected_version
		{"taskflow_touch", 4},          // id, actor, lease_minutes, expected_version
		{"taskflow_complete", 1},       // id
		{"taskflow_block", 2},          // id, reason
		{"taskflow_unblock", 2},        // id, description
		{"taskflow_delete", 1},         // id
		{"taskflow_restore", 1},        // id
		{"taskflow_list", 9},           // status, milestone, sprint, actor, block_reason, query, sort_by, limit, offset
		{"taskflow_reset_timedout", 1}, // minutes
		{"taskflow_stats", 0},
		{"taskflow_doctor", 0},
		{"taskflow_log_add", 4},    // actor, content, category, task_id
		{"taskflow_log_search", 8}, // query, category, task_id, actor, since, until, limit, offset
		{"taskflow_log_tail", 6},   // limit, category, task_id, actor, since, until
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			s, ok := shapes[tc.tool]
			if !ok {
				t.Fatalf("tool %q not found", tc.tool)
			}
			if got := len(s.Properties); got != tc.wantCount {
				t.Errorf("arg count = %d, want %d (args: %v)", got, tc.wantCount, s.Properties)
			}
		})
	}
}

func TestPluginRequiredArgs(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	cases := []struct {
		tool string
		want []string
	}{
		{"taskflow_add", []string{"id", "title", "description", "milestone"}},
		{"taskflow_update", []string{"id"}},
		{"taskflow_start", []string{"id", "actor"}},
		{"taskflow_touch", []string{"id", "actor"}},
		{"taskflow_complete", []string{"id"}},
		{"taskflow_block", []string{"id", "reason"}},
		{"taskflow_unblock", []string{"id"}},
		{"taskflow_delete", []string{"id"}},
		{"taskflow_restore", []string{"id"}},
		{"taskflow_list", []string{}},
		{"taskflow_reset_timedout", []string{}},
		{"taskflow_stats", []string{}},
		{"taskflow_doctor", []string{}},
		{"taskflow_log_add", []string{"actor", "content"}},
		{"taskflow_log_search", []string{}},
		{"taskflow_log_tail", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			s, ok := shapes[tc.tool]
			if !ok {
				t.Fatalf("tool %q not found", tc.tool)
			}
			got := s.Required
			if got == nil {
				got = []string{}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("required = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("required = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestPluginSortByEnum(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	// The sort_by enum must mirror db.ValidSortKeys exactly.
	wantEnum := []string{"status", "milestone", "sprint", "created", "updated", "id", "title", "description", "actor"}

	listTools := []string{"taskflow_list"}
	for _, name := range listTools {
		t.Run(name, func(t *testing.T) {
			s, ok := shapes[name]
			if !ok {
				t.Fatalf("tool %q not found", name)
			}
			sortBy, ok := s.Properties["sort_by"]
			if !ok {
				t.Fatalf("tool %q has no sort_by arg", name)
			}
			if len(sortBy.Enum) != len(wantEnum) {
				t.Fatalf("sort_by enum = %v, want %v", sortBy.Enum, wantEnum)
			}
			for i := range wantEnum {
				if sortBy.Enum[i] != wantEnum[i] {
					t.Fatalf("sort_by enum = %v, want %v", sortBy.Enum, wantEnum)
				}
			}
		})
	}

	// Non-list tools must not carry enums.
	add, ok := shapes["taskflow_add"]
	if !ok {
		t.Fatal("tool taskflow_add not found")
	}
	for argName, prop := range add.Properties {
		if len(prop.Enum) != 0 {
			t.Errorf("taskflow_add arg %q carries an unexpected enum %v", argName, prop.Enum)
		}
	}
}

func TestPluginLogToolSchemas(t *testing.T) {
	intro := runGeneratedPlugin(t, testDir(t), generator.DefaultToolWrapperOptions())
	shapes := toolMap(t, intro)

	logTools := []string{"taskflow_log_add", "taskflow_log_search", "taskflow_log_tail"}
	for _, name := range logTools {
		t.Run(name+".category", func(t *testing.T) {
			s, ok := shapes[name]
			if !ok {
				t.Fatalf("tool %q not found", name)
			}
			category, ok := s.Properties["category"]
			if !ok {
				t.Fatalf("tool %q has no category arg", name)
			}
			if len(category.Enum) != len(db.ValidCategories) {
				t.Fatalf("category enum = %v, want %v", category.Enum, db.ValidCategories)
			}
			for i := range db.ValidCategories {
				if category.Enum[i] != db.ValidCategories[i] {
					t.Fatalf("category enum = %v, want %v", category.Enum, db.ValidCategories)
				}
			}
		})
	}

	minimums := []struct {
		tool string
		arg  string
		want float64
	}{
		{"taskflow_log_search", "limit", 1},
		{"taskflow_log_search", "offset", 0},
		{"taskflow_log_tail", "limit", 1},
	}
	for _, tc := range minimums {
		t.Run(tc.tool+"."+tc.arg+".minimum", func(t *testing.T) {
			s, ok := shapes[tc.tool]
			if !ok {
				t.Fatalf("tool %q not found", tc.tool)
			}
			prop, ok := s.Properties[tc.arg]
			if !ok {
				t.Fatalf("tool %q has no %s arg", tc.tool, tc.arg)
			}
			if prop.Minimum == nil {
				t.Fatalf("%s.%s has no minimum, want %v", tc.tool, tc.arg, tc.want)
			}
			if *prop.Minimum != tc.want {
				t.Errorf("%s.%s minimum = %v, want %v", tc.tool, tc.arg, *prop.Minimum, tc.want)
			}
		})
	}

	// log_add is the only log tool with required arguments.
	add, ok := shapes["taskflow_log_add"]
	if !ok {
		t.Fatal("tool taskflow_log_add not found")
	}
	wantRequired := []string{"actor", "content"}
	if len(add.Required) != len(wantRequired) {
		t.Fatalf("log_add required = %v, want %v", add.Required, wantRequired)
	}
	for i := range wantRequired {
		if add.Required[i] != wantRequired[i] {
			t.Fatalf("log_add required = %v, want %v", add.Required, wantRequired)
		}
	}
}

func TestPluginVersionMatchesPackageVersion(t *testing.T) {
	// The plugin embeds internal/version.Version; this pins the release
	// coupling described in SPEC 11.3.
	if version.Version != "0.4.0" {
		t.Fatalf("version.Version = %q, want 0.4.0", version.Version)
	}
	src, err := generator.GenerateToolWrapper(&generator.ToolWrapperOptions{BinaryPath: "taskflow", Version: version.Version})
	if err != nil {
		t.Fatalf("GenerateToolWrapper: %v", err)
	}
	want := `const TASKFLOW_PLUGIN_VERSION = "` + version.Version + `";`
	if !strings.Contains(src, want) {
		t.Errorf("generated plugin missing %s", want)
	}
}

// ── execution tests ──────────────────────────────────────────────────────────

// TestPluginExecutesRealBinary drives the generated plugin's tools through
// full taskflow CLI runs against the binary built by TestMain. The DB lives
// under TASKFLOW_DIR (an absolute scratch path); the fake session resolver
// points the spawn at an empty scratch directory, and the test also proves
// the per-session directory really drives the spawn cwd by making one
// session's directory nonexistent (the spawn must fail) and another session's
// lookup throw (the plugin-directory fallback must be used).
func TestPluginExecutesRealBinary(t *testing.T) {
	dir := testDir(t)
	writePlugin(t, dir, generator.DefaultToolWrapperOptions())

	scratch := t.TempDir()
	sessionDir := filepath.Join(scratch, "sessiondir")
	missingDir := filepath.Join(scratch, "no-such-session-dir")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatalf("create session dir: %v", err)
	}

	t.Setenv("TASKFLOW_DIR", filepath.Join(scratch, "data"))
	t.Setenv("TASKFLOW_TEST_BINARY", testBinary)
	t.Setenv("TASKFLOW_TEST_SESSION_DIR", sessionDir)
	t.Setenv("TASKFLOW_TEST_MISSING_DIR", missingDir)

	driver := `
import plugin from "./plugin.mjs";

const assert = (cond, msg) => { if (!cond) throw new Error("assert failed: " + msg); };

const added = [];
const editor = {
  namespace: () => {},
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const byName = (name) => {
  const tool = added.find((x) => x.name === name);
  if (!tool) throw new Error("missing tool " + name);
  return tool;
};
const session = {
  get: async (input) => {
    if (input && input.sessionID === "ses_bogus_cwd") {
      return { location: { directory: process.env.TASKFLOW_TEST_MISSING_DIR } };
    }
    if (input && input.sessionID === "ses_throws") {
      throw new Error("session lookup unavailable");
    }
    return { location: { directory: process.env.TASKFLOW_TEST_SESSION_DIR } };
  },
};
const ctx = {
  options: { binaryPath: process.env.TASKFLOW_TEST_BINARY },
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session,
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);

const baseCtx = { sessionID: "ses_test", agent: "build", messageID: "msg_1", id: "call_1", signal: new AbortController().signal, progress: async () => {} };
const parse = (text) => JSON.parse(text);

// 1. add returns the JSON envelope (the plugin sets TASKFLOW_FORMAT=json).
let res = await byName("add").execute({ id: "t1", title: "Sample", description: "Sample task", milestone: "demo" }, baseCtx);
assert(res.content.includes('"operation":"add"'), "add output missing operation: " + res.content);
assert(res.content.includes('"id":"t1"'), "add output missing id: t1");
assert(res.content.includes('"status":"todo"'), "add output missing status todo");

// 2. start claims the task atomically; a second start fails.
res = await byName("start").execute({ id: "t1", actor: "agent:a" }, baseCtx);
assert(res.content.includes('"status":"in_progress"'), "start output missing in_progress: " + res.content);
let startFailed = false;
try {
  await byName("start").execute({ id: "t1", actor: "agent:b" }, baseCtx);
} catch (err) {
  startFailed = true;
  const msg = String(err && err.message ? err.message : err);
  assert(msg.includes("INVALID_STATUS_TRANSITION") || msg.includes("cannot be started"), "unexpected second-start error: " + msg);
}
assert(startFailed, "the second start must fail");

// 3. list with the status array shows the task.
res = await byName("list").execute({ status: ["in_progress"] }, baseCtx);
const inProgress = parse(res.content);
assert(Array.isArray(inProgress.tasks) && inProgress.tasks.length === 1, "expected one in-progress task: " + res.content);
assert(inProgress.tasks[0].id === "t1", "in-progress task id mismatch: " + JSON.stringify(inProgress.tasks[0]));
assert(inProgress.tasks[0].status === "in_progress", "in-progress task status mismatch");
assert(inProgress.has_more === false, "list envelope must use has_more");

// 4. complete marks the task done.
res = await byName("complete").execute({ id: "t1" }, baseCtx);
assert(res.content.includes('"status":"done"'), "complete output missing done: " + res.content);

// 5. list blocked shows nothing.
res = await byName("list").execute({ status: ["blocked"] }, baseCtx);
const blocked = parse(res.content);
assert(Array.isArray(blocked.tasks) && blocked.tasks.length === 0, "expected zero blocked tasks: " + res.content);

// 6. reset_timedout returns its JSON document.
res = await byName("reset_timedout").execute({ minutes: 30 }, baseCtx);
const reset = parse(res.content);
assert(reset.operation === "reset-timedout", "unexpected reset output: " + res.content);

// 7. A session directory that does not exist must drive the spawn cwd: the
// CLI spawn has to fail, which proves the per-session directory is used.
let bogusFailed = false;
try {
  await byName("complete").execute({ id: "t1" }, { ...baseCtx, sessionID: "ses_bogus_cwd" });
} catch (err) {
  bogusFailed = true;
  const msg = String(err && err.message ? err.message : err);
  assert(msg.startsWith("taskflow complete failed:"), "unexpected error for bogus session dir: " + msg);
}
assert(bogusFailed, "expected the bogus session directory to fail the spawn");

// 8. A throwing session lookup falls back to the plugin directory and the
// tool still runs.
res = await byName("list").execute({ status: ["done"] }, { ...baseCtx, sessionID: "ses_throws" });
const done = parse(res.content);
assert(Array.isArray(done.tasks) && done.tasks.length === 1 && done.tasks[0].id === "t1", "expected t1 in done tasks: " + res.content);

console.log(JSON.stringify({ ok: true }));
`
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	out := runNode(t, driverPath)
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("driver did not report ok: %s", out)
	}
}

// TestPluginExecutesLogToolsRealBinary proves the rendered two-token CLI
// paths really reach `taskflow log add/search/tail`: each tool is executed
// through the generated plugin against the real binary built by TestMain.
func TestPluginExecutesLogToolsRealBinary(t *testing.T) {
	dir := testDir(t)
	writePlugin(t, dir, generator.DefaultToolWrapperOptions())

	scratch := t.TempDir()
	sessionDir := filepath.Join(scratch, "sessiondir")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatalf("create session dir: %v", err)
	}

	t.Setenv("TASKFLOW_DIR", filepath.Join(scratch, "data"))
	t.Setenv("TASKFLOW_TEST_BINARY", testBinary)
	t.Setenv("TASKFLOW_TEST_SESSION_DIR", sessionDir)

	driver := `
import plugin from "./plugin.mjs";

const assert = (cond, msg) => { if (!cond) throw new Error("assert failed: " + msg); };

const added = [];
const editor = {
  namespace: () => {},
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const byName = (name) => {
  const tool = added.find((x) => x.name === name);
  if (!tool) throw new Error("missing tool " + name);
  return tool;
};
const ctx = {
  options: { binaryPath: process.env.TASKFLOW_TEST_BINARY },
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session: { get: async () => ({ location: { directory: process.env.TASKFLOW_TEST_SESSION_DIR } }) },
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);

const baseCtx = { sessionID: "ses_test", agent: "build", messageID: "msg_1", id: "call_1", signal: new AbortController().signal, progress: async () => {} };
const content = "log-m6 plugin smoke test";

const added2 = await byName("log_add").execute({ actor: "agent:test", content, category: "note" }, baseCtx);
assert(added2.content.includes("\"status\":\"ok\""), "log_add output missing status ok: " + added2.content);
assert(added2.content.includes("\"id\":\"log-"), "log_add output missing generated id: " + added2.content);

const searched = await byName("log_search").execute({ query: "plugin" }, baseCtx);
assert(searched.content.includes("\"entries\""), "log_search output missing entries: " + searched.content);
assert(searched.content.includes("\"excerpt\""), "log_search output missing excerpt: " + searched.content);

const tailed = await byName("log_tail").execute({ limit: 1 }, baseCtx);
assert(tailed.content.includes("\"content\""), "log_tail output missing content: " + tailed.content);
assert(tailed.content.includes(content), "log_tail output missing the synthetic content: " + tailed.content);

console.log(JSON.stringify({ ok: true }));
`
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	out := runNode(t, driverPath)
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("driver did not report ok: %s", out)
	}
}

// TestPluginSurfacesCliErrors checks that a failing CLI run surfaces as a
// rejected tool promise carrying the CLI's JSON error payload: executing
// complete with an unknown task ID must make node exit non-zero with the
// wrapped error on stderr.
func TestPluginSurfacesCliErrors(t *testing.T) {
	dir := testDir(t)
	writePlugin(t, dir, generator.DefaultToolWrapperOptions())

	scratch := t.TempDir()
	t.Setenv("TASKFLOW_DIR", filepath.Join(scratch, "data"))
	t.Setenv("TASKFLOW_TEST_BINARY", testBinary)

	driver := `
import plugin from "./plugin.mjs";

const added = [];
const editor = {
  namespace: () => {},
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const ctx = {
  options: { binaryPath: process.env.TASKFLOW_TEST_BINARY },
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session: { get: async () => ({ location: { directory: process.cwd() } }) },
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);

const baseCtx = { sessionID: "ses_test", agent: "build", messageID: "msg_1", id: "call_1", signal: new AbortController().signal, progress: async () => {} };

const tool = added.find((x) => x.name === "complete");
if (!tool) throw new Error("missing tool complete");
try {
  await tool.execute({ id: "nope-missing" }, baseCtx);
  console.error("EXPECTED_FAILURE: the tool call unexpectedly succeeded");
  process.exit(1);
} catch (err) {
  console.error("EXPECTED_FAILURE: " + (err && err.message ? err.message : String(err)));
  process.exit(1);
}
`
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	stderr := runNodeExpectFailure(t, driverPath)

	// The plugin wraps the CLI failure as "taskflow complete failed:" plus the
	// CLI's JSON error body ({"status":"error",...} with the task-not-found
	// message; verified against cmd/complete.go + internal/clierr).
	for _, want := range []string{
		"EXPECTED_FAILURE: taskflow complete failed:",
		`"status":"error"`,
		"No task found with id",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q; stderr:\n%s", want, stderr)
		}
	}
}

// TestPluginRejectsMissingBinary checks the version gate: with a binaryPath
// that cannot be spawned, executing any tool must reject with the plugin's
// missing-binary message before the CLI runs.
func TestPluginRejectsMissingBinary(t *testing.T) {
	dir := testDir(t)
	writePlugin(t, dir, generator.DefaultToolWrapperOptions())

	scratch := t.TempDir()
	t.Setenv("TASKFLOW_DIR", filepath.Join(scratch, "data"))

	driver := `
import plugin from "./plugin.mjs";

const added = [];
const editor = {
  namespace: () => {},
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const ctx = {
  options: { binaryPath: "definitely-not-a-real-binary-tf" },
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session: { get: async () => ({ location: { directory: process.cwd() } }) },
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);

const baseCtx = { sessionID: "ses_test", agent: "build", messageID: "msg_1", id: "call_1", signal: new AbortController().signal, progress: async () => {} };

const tool = added.find((x) => x.name === "complete");
if (!tool) throw new Error("missing tool complete");
try {
  await tool.execute({ id: "whatever" }, baseCtx);
  console.error("EXPECTED_FAILURE: the tool call unexpectedly succeeded");
  process.exit(1);
} catch (err) {
  console.error("EXPECTED_FAILURE: " + (err && err.message ? err.message : String(err)));
  process.exit(1);
}
`
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	stderr := runNodeExpectFailure(t, driverPath)

	if !strings.Contains(stderr, "is missing, not on PATH, or too old") {
		t.Errorf("stderr missing the missing-binary message; stderr:\n%s", stderr)
	}
}

// ── version-gate tests (fake binary) ─────────────────────────────────────────

// fakeEditorSetup is the driver preamble shared by the fake-binary tests: it
// imports the plugin, collects the registered tools through a fake editor,
// and exposes byName plus a base call context. Plugin options come from the
// TASKFLOW_TEST_PLUGIN_OPTIONS env var (an empty object when unset); the
// FAKE_* variables reach the fake binary through the inherited environment.
const fakeEditorSetup = `
import plugin from "./plugin.mjs";
import { readFileSync } from "node:fs";

const added = [];
const editor = {
  namespace: () => {},
  add: (tool) => { added.push(tool); },
  list: () => [...added],
  get: (id) => added.find((tool) => "taskflow_" + tool.name === id),
  update: () => {},
  remove: () => {},
};
const byName = (name) => {
  const tool = added.find((x) => x.name === name);
  if (!tool) throw new Error("missing tool " + name);
  return tool;
};
const pluginOptions = JSON.parse(process.env.TASKFLOW_TEST_PLUGIN_OPTIONS || "{}");
const ctx = {
  options: pluginOptions,
  location: { directory: process.cwd(), project: { id: "test", directory: process.cwd(), canonical: process.cwd() } },
  session: { get: async () => ({ location: { directory: process.cwd() } }) },
  tool: { transform: async (cb) => { cb(editor); } },
};
await plugin.setup(ctx);

const baseCtx = { sessionID: "ses_test", agent: "build", messageID: "msg_1", id: "call_1", signal: new AbortController().signal, progress: async () => {} };
`

// writeFakeBinaryDriver generates the plugin, writes driverSource next to it
// as driver.mjs, and returns the driver path. Call runNode or
// runNodeExpectFailure on the returned path; the FAKE_* and
// TASKFLOW_TEST_PLUGIN_OPTIONS env vars are set by the test with t.Setenv and
// reach node and the fake binary through process inheritance.
func writeFakeBinaryDriver(t *testing.T, dir string, opts *generator.ToolWrapperOptions, driverSource string) string {
	t.Helper()
	writePlugin(t, dir, opts)
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driverSource), 0600); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	return driverPath
}

// TestPluginVersionGateRejectsIncompatibleBinary generates the plugin for
// taskflow 1.0.0 and points it at the fake binary reporting 9.9.9: executing
// any tool must reject with the generated-for message and the regeneration
// instruction.
func TestPluginVersionGateRejectsIncompatibleBinary(t *testing.T) {
	dir := testDir(t)
	t.Setenv("TASKFLOW_TEST_PLUGIN_OPTIONS", fmt.Sprintf(`{"binaryPath":%q}`, fakeBinary))
	t.Setenv("FAKE_VERSION", "taskflow version 9.9.9")

	driver := fakeEditorSetup + `
try {
  await byName("complete").execute({ id: "whatever" }, baseCtx);
  console.error("EXPECTED_FAILURE: the tool call unexpectedly succeeded");
  process.exit(1);
} catch (err) {
  console.error("EXPECTED_FAILURE: " + (err && err.message ? err.message : String(err)));
  process.exit(1);
}
`
	stderr := runNodeExpectFailure(t, writeFakeBinaryDriver(t, dir, &generator.ToolWrapperOptions{BinaryPath: "taskflow", Version: "1.0.0"}, driver))

	for _, want := range []string{
		"generated for taskflow 1.0.0",
		"regenerate the plugin",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q; stderr:\n%s", want, stderr)
		}
	}
}

// TestPluginVersionGateRejectsGarbageVersion points the plugin at the fake
// binary printing an unparseable version: executing a tool must reject with
// the not-a-semver message.
func TestPluginVersionGateRejectsGarbageVersion(t *testing.T) {
	dir := testDir(t)
	t.Setenv("TASKFLOW_TEST_PLUGIN_OPTIONS", fmt.Sprintf(`{"binaryPath":%q}`, fakeBinary))
	t.Setenv("FAKE_VERSION", "not a semver at all")

	driver := fakeEditorSetup + `
try {
  await byName("complete").execute({ id: "whatever" }, baseCtx);
  console.error("EXPECTED_FAILURE: the tool call unexpectedly succeeded");
  process.exit(1);
} catch (err) {
  console.error("EXPECTED_FAILURE: " + (err && err.message ? err.message : String(err)));
  process.exit(1);
}
`
	stderr := runNodeExpectFailure(t, writeFakeBinaryDriver(t, dir, &generator.ToolWrapperOptions{BinaryPath: "taskflow", Version: "1.0.0"}, driver))

	if !strings.Contains(stderr, "not a semver") {
		t.Errorf("stderr missing the unparseable-version message; stderr:\n%s", stderr)
	}
}

// TestPluginVersionGateProbesOnce runs one tool twice against the fake
// binary: the invocation log must show exactly one version probe (the
// per-process cached checkVersion) and two list runs.
func TestPluginVersionGateProbesOnce(t *testing.T) {
	dir := testDir(t)
	logPath := filepath.Join(dir, "fake-invocations.log")
	t.Setenv("TASKFLOW_TEST_PLUGIN_OPTIONS", fmt.Sprintf(`{"binaryPath":%q}`, fakeBinary))
	t.Setenv("FAKE_LOG", logPath)

	driver := fakeEditorSetup + `
const logPath = process.env.FAKE_LOG;
if (!logPath) throw new Error("FAKE_LOG not set");
const countLines = (name) => readFileSync(logPath, "utf-8").split("\n").filter((line) => line.trim() === name).length;
const first = await byName("list").execute({}, baseCtx);
if (!first.content.includes("\"tasks\"")) throw new Error("unexpected first list output: " + first.content);
const second = await byName("list").execute({}, baseCtx);
if (!second.content.includes("\"tasks\"")) throw new Error("unexpected second list output: " + second.content);
const versionLines = countLines("version");
const listLines = countLines("list");
if (versionLines !== 1) throw new Error("expected exactly one version probe, got " + versionLines);
if (listLines !== 2) throw new Error("expected two list invocations, got " + listLines);
console.log(JSON.stringify({ ok: true, versionProbes: versionLines, listCalls: listLines }));
`
	out := runNode(t, writeFakeBinaryDriver(t, dir, &generator.ToolWrapperOptions{BinaryPath: "taskflow", Version: "1.0.0"}, driver))
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("driver did not report ok: %s", out)
	}

	// Double-check the log from the Go side: one version probe, two list runs.
	logBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fake invocation log: %v", err)
	}
	logged := string(logBytes)
	if count := strings.Count(logged, "version\n"); count != 1 {
		t.Errorf("fake binary version probe count = %d, want 1 (log: %q)", count, logged)
	}
	if count := strings.Count(logged, "list\n"); count != 2 {
		t.Errorf("fake binary list invocation count = %d, want 2 (log: %q)", count, logged)
	}
}

// TestPluginUsesDefaultBinaryWhenOptionAbsent generates the plugin with the
// fake binary path as BinaryPath and sets up with empty plugin options: the
// DEFAULT_BINARY fallback must point execution at the fake binary.
func TestPluginUsesDefaultBinaryWhenOptionAbsent(t *testing.T) {
	dir := testDir(t)

	// TASKFLOW_TEST_PLUGIN_OPTIONS stays unset, so the driver's fake ctx
	// passes options: {}.
	driver := fakeEditorSetup + `
const res = await byName("list").execute({}, baseCtx);
if (!res.content.includes("\"tasks\"")) throw new Error("unexpected list output: " + res.content);
const listed = JSON.parse(res.content);
if (listed.total !== 0) throw new Error("expected total 0 from the fake binary");
console.log(JSON.stringify({ ok: true }));
`
	out := runNode(t, writeFakeBinaryDriver(t, dir, &generator.ToolWrapperOptions{BinaryPath: fakeBinary, Version: "0.0.0"}, driver))
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("driver did not report ok: %s", out)
	}
}

// TestPluginCancelsOnAbortedSignal lets the fake binary stall for 2 seconds
// and aborts the call context's signal 300 ms in: the execute promise must
// reject with the cancellation message and the node process must finish
// normally (no wall-clock assertion).
func TestPluginCancelsOnAbortedSignal(t *testing.T) {
	dir := testDir(t)
	t.Setenv("TASKFLOW_TEST_PLUGIN_OPTIONS", fmt.Sprintf(`{"binaryPath":%q}`, fakeBinary))
	t.Setenv("FAKE_SLEEP_MS", "2000")

	driver := fakeEditorSetup + `
const controller = new AbortController();
setTimeout(() => controller.abort(), 300);
let message = "";
try {
  await byName("complete").execute({ id: "whatever" }, { ...baseCtx, signal: controller.signal });
  console.error("EXPECTED_FAILURE: the tool call unexpectedly succeeded");
  process.exit(1);
} catch (err) {
  message = String(err && err.message ? err.message : err);
}
if (!/was canceled/.test(message)) {
  console.error("EXPECTED_CANCELLATION but got: " + message);
  process.exit(1);
}
console.log(JSON.stringify({ ok: true, message: message }));
`
	out := runNode(t, writeFakeBinaryDriver(t, dir, generator.DefaultToolWrapperOptions(), driver))
	if !strings.Contains(out, `"ok":true`) {
		t.Fatalf("driver did not report ok: %s", out)
	}
	if !strings.Contains(out, "was canceled") {
		t.Errorf("driver output missing the cancellation message: %s", out)
	}
}
