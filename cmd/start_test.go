package cmd

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

func setupStartCommand() *cobra.Command {
	startJSON = ""
	return startCmd
}

func TestStartCmdUse(t *testing.T) {
	cmd := setupStartCommand()
	if cmd.Use != "start" {
		t.Errorf("Use = %v, want %v", cmd.Use, "start")
	}
}

func TestStartCmdShort(t *testing.T) {
	cmd := setupStartCommand()
	if cmd.Short == "" {
		t.Error("Short should not be empty")
	}
}

func TestStartCmdLong(t *testing.T) {
	cmd := setupStartCommand()
	if cmd.Long == "" {
		t.Error("Long should not be empty")
	}
}

func TestStartCmdArgs(t *testing.T) {
	cmd := setupStartCommand()
	if cmd.Args == nil {
		t.Error("Expected Args validator to be set")
	}
}

func TestStartCmdFlags(t *testing.T) {
	cmd := setupStartCommand()

	flags := cmd.Flags()
	if flags.Lookup("json") == nil {
		t.Error("Expected 'json' flag to exist")
	}
}

func TestStartCmdFlagShorthands(t *testing.T) {
	cmd := setupStartCommand()

	jsonFlag := cmd.Flags().Lookup("json")
	if jsonFlag != nil && jsonFlag.Shorthand != "j" {
		t.Errorf("Expected 'json' shorthand to be 'j', got %s", jsonFlag.Shorthand)
	}
}

func TestStartCmdFlagDescriptions(t *testing.T) {
	cmd := setupStartCommand()

	jsonFlag := cmd.Flags().Lookup("json")
	if jsonFlag != nil && jsonFlag.Usage == "" {
		t.Error("JSON flag should have usage description")
	}
}

func TestStartCmdExample(t *testing.T) {
	cmd := setupStartCommand()

	if cmd.Example == "" {
		t.Error("Example should not be empty")
	}
}

func TestStartCmdHasSubcommands(t *testing.T) {
	cmd := setupStartCommand()

	if len(cmd.Commands()) != 0 {
		t.Error("Start command should not have subcommands")
	}
}

func TestStartCmdHelp(t *testing.T) {
	cmd := setupStartCommand()

	buf := new(bytes.Buffer)
	cmd.SetOutput(buf)

	err := cmd.Help()
	if err != nil {
		t.Logf("Help returned error: %v", err)
	}

	output := buf.String()
	if output == "" {
		t.Error("Expected help output")
	}
}

func TestStartCmdExecute(t *testing.T) {
	cmd := setupStartCommand()

	cmdName := cmd.Name()
	if cmdName != "start" {
		t.Errorf("Command name = %v, want %v", cmdName, "start")
	}
}
