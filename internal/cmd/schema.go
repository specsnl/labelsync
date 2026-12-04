package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/specsnl/labelsync/internal/config"
	"github.com/specsnl/labelsync/internal/labelsync"
)

func newSchemaCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the config file's JSON Schema",
		Long: `Print the JSON Schema for the config file, for editor completion and checking.

  labelsync schema > labels.schema.json

The same schema is published at ` + labelsync.SchemaURL + `, and the
files init and export write name it on their first line:

  ` + config.SchemaModeline + `

The schema helps an editor; labelsync's own validation is still the authority,
and checks the rules a schema cannot express.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			// Straight to the stream, as export does: the schema is a file, and
			// --output=json would only wrap a JSON document in another one.
			if _, err := app.Stdout.Write(config.Schema()); err != nil {
				return fmt.Errorf("writing the schema: %w", err)
			}

			return nil
		},
	}
}
