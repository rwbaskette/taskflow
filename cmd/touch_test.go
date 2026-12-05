package cmd

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

func setupTouchCommand() *cobra.Command {
	touchJSON = ""
	return touchCmd
}

func TestTouchCmdUse(t *testing.T) {
	cmd := setupTouchCommand()
	if cmd.Use != "touch" {
		t.Errorf("Use = %v, want %v", cmd.Use, "touch")
	}
}

func TestTouchCmdShort(t *testing.T) {
	cmd := setupTouchCommand()
	if cmd.Short == "" {
		t.Error("Short should not be empty")
	}
}

func TestTouchCmdLong(t *testing.T) {
	cmd := setupTouchCommand()
	if cmd.Long == "" {
		t.Error("Long should not be empty")
	}
}

func TestTouchCmdExample(t *testing.T) {
	cmd := setupTouchCommand()
	if cmd.Example == "" {
		t.Error("Example should not be empty")
	}
}

func TestTouchCmdArgs(t *testing.T) {
	cmd := setupTouchCommand()
	if cmd.Args == nil {
		t.Error("Expected Args validator to be set")
	}
}

func TestTouchCmdFlags(t *testing.T) {
	cmd := setupTouchCommand()

	flags := cmd.Flags()
	if flags.Lookup("json") == nil {
		t.Error("Expected 'json' flag to exist")
	}
}

func TestTouchCmdFlagShorthands(t *testing.T) {
	cmd := setupTouchCommand()

	jsonFlag := cmd.Flags().Lookup("json")
	if jsonFlag != nil && jsonFlag.Shorthand != "j" {
		t.Errorf("Expected 'json' shorthand to be 'j', got %s", jsonFlag.Shorthand)
	}
}

func TestTouchCmdFlagDescriptions(t *testing.T) {
	cmd := setupTouchCommand()

	jsonFlag := cmd.Flags().Lookup("json")
	if jsonFlag != nil && jsonFlag.Usage == "" {
		t.Error("JSON flag should have usage description")
	}
}

func TestTouchCmdHasSubcommands(t *testing.T) {
	cmd := setupTouchCommand()

	if len(cmd.Commands()) != 0 {
		t.Error("Touch command should not have subcommands")
	}
}

func TestTouchCmdName(t *testing.T) {
	cmd := setupTouchCommand()

	cmdName := cmd.Name()
	if cmdName != "touch" {
		t.Errorf("Command name = %v, want %v", cmdName, "touch")
	}
}

func TestTouchCmdHelp(t *testing.T) {
	cmd := setupTouchCommand()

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
