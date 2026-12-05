package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/generator"
	"github.com/rwbaskette/taskflow/internal/version"
)

// cleanAndValidatePath sanitizes a file path and ensures it doesn't escape
// the allowed directory. (Moved here from pkg/generator: the tool-wrapper
// command is its only caller.)
func cleanAndValidatePath(outputPath string, allowedDir string) (string, error) {
	// Convert allowed dir to absolute
	absAllowed, err := filepath.Abs(allowedDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve allowed directory: %w", err)
	}

	// For relative output paths, join with the allowed dir first; absolute
	// paths are validated as-is. (filepath.Abs never fails on an absolute
	// path, so the old separate abs-branch add-on call was a no-op.)
	joined := outputPath
	if !filepath.IsAbs(outputPath) {
		joined = filepath.Join(absAllowed, outputPath)
	}
	cleaned := filepath.Clean(joined)

	// Verify the cleaned path is still within allowed dir
	if !strings.HasPrefix(cleaned, absAllowed+string(filepath.Separator)) && cleaned != absAllowed {
		return "", fmt.Errorf("path traversal detected: %s is not within %s", outputPath, allowedDir)
	}

	return cleaned, nil
}

var (
	outputFile string
	binaryPath string
)

var toolWrapperCmd = &cobra.Command{
	Use:   "tool-wrapper",
	Short: "Generate an OpenCode 2.0 plugin for the taskflow CLI",
	Long: `Generate a complete OpenCode 2.0 plugin for taskflow CLI integration.

This command creates a plugin file that default-exports Plugin.define and
registers the taskflow_* tools through ctx.tool.transform. Each tool runs the
taskflow CLI in the session's working directory, and the plugin gates
execution on a taskflow version check.`,
	Example: `  # Generate the plugin for OpenCode integration
  taskflow tool-wrapper

  # Generate with a custom binary name
  taskflow tool-wrapper --binary-path my-task

  # Save where OpenCode 2.0 auto-discovers it
  taskflow tool-wrapper --output .opencode/plugins/taskflow.ts`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		// displayPath is the caller-supplied path used in the JSON document;
		// outputFile is replaced with the validated absolute path below.
		displayPath := outputFile

		// Build options
		toolOpts := &generator.ToolWrapperOptions{
			BinaryPath: binaryPath,
			Version:    version.Version,
		}

		// Validate output file path if specified
		if outputFile != "" {
			// Get the current working directory as allowed base
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("could not determine working directory: %w", err)
			}
			// Clean and validate the path
			cleanPath, err := cleanAndValidatePath(outputFile, cwd)
			if err != nil {
				return err
			}
			// Ensure the directory exists. cleanPath is always absolute, so
			// filepath.Dir never returns "." or ""; and MkdirAll on an
			// existing directory is a no-op, so no guard is needed.
			if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
				return fmt.Errorf("creating directory: %w", err)
			}
			outputFile = cleanPath
		}

		// Generate code
		code, err := generator.GenerateToolWrapper(toolOpts)
		if err != nil {
			return fmt.Errorf("generating code: %w", err)
		}

		// Output to file or stdout
		if outputFile != "" {
			if err := os.WriteFile(outputFile, []byte(code), 0644); err != nil {
				return fmt.Errorf("writing to file: %w", err)
			}
			if jsonOutput() {
				emitJSON(struct {
					Status    string `json:"status"`
					Operation string `json:"operation"`
					Path      string `json:"path"`
					Version   string `json:"version"`
				}{
					Status:    "ok",
					Operation: "tool-wrapper",
					Path:      displayPath,
					Version:   version.Version,
				})
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Generated plugin file: %s\n", outputFile)
			return nil
		}
		_, err = fmt.Fprint(cmd.OutOrStdout(), code)
		return err
	},
}

func init() {
	rootCmd.AddCommand(toolWrapperCmd)

	toolWrapperCmd.Flags().StringVarP(&outputFile, "output", "o", "", "Output file path (prints to stdout if not specified)")
	toolWrapperCmd.Flags().StringVarP(&binaryPath, "binary-path", "b", "taskflow", "Binary path for taskflow command")
}
