// PicoOraClaw - Oracle AI Database layer.
//
// Package oraclecmd exposes the Oracle AI Database maintenance commands
// (schema setup, inspection, digests, re-embedding, consolidation, code
// graph indexing/search, demo seeding) as cobra subcommands. The command
// bodies predate the cobra CLI and parse their own flags from cliArgs, so
// each wrapper disables cobra flag parsing and forwards raw arguments.

package oraclecmd

import (
	"github.com/spf13/cobra"
)

// cliArgs mirrors the legacy os.Args layout: [binary, command, args...].
var cliArgs []string

func wrap(use, short, example string, run func()) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		Example:            example,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, a := range args {
				if a == "--help" || a == "-h" {
					return cmd.Help()
				}
			}
			cliArgs = append([]string{"picooraclaw", cmd.Name()}, args...)
			run()
			return nil
		},
	}
}

// NewCommands returns all Oracle AI Database subcommands.
func NewCommands() []*cobra.Command {
	return []*cobra.Command{
		wrap("setup-oracle", "Initialize Oracle AI Database schema and ONNX embedding model",
			"picooraclaw setup-oracle\npicooraclaw setup-oracle --onnx-dir /models --onnx-file all_MiniLM_L12_v2.onnx",
			setupOracleCmd),
		wrap("oracle-inspect", "Inspect data stored in Oracle AI Database",
			"picooraclaw oracle-inspect\npicooraclaw oracle-inspect memories -s \"coffee\"",
			oracleInspectCmd),
		wrap("digest", "Generate a retrospective from transcripts and memories",
			"picooraclaw digest --days 7", digestCmd),
		wrap("reindex", "Recompute embeddings for Oracle tables",
			"picooraclaw reindex --scope memories", reindexCmd),
		wrap("consolidate", "Promote successful episodes into long-term memories",
			"picooraclaw consolidate", consolidateCmd),
		wrap("index", "Parse a repository into the Oracle code knowledge graph",
			"picooraclaw index ~/src/myrepo", indexCmd),
		wrap("code-search", "Search the indexed codebase (natural language or callers/callees)",
			"picooraclaw code-search --query \"where is auth handled\"", codeSearchCmd),
		wrap("seed-demo", "Populate Oracle AI Database with realistic demo data",
			"picooraclaw seed-demo", seedDemoCmd),
	}
}
