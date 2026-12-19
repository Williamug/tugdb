package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/williamug/tugdb/internal/connection"
	"github.com/williamug/tugdb/internal/database"
)

func newInspectCmd(e *env) *cobra.Command {
	var showTables bool
	cmd := &cobra.Command{
		Use:   "inspect <connection>",
		Short: "Inspect a database server and schema (reads metadata only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, conn, err := e.open(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			defer conn.Close()
			inv, err := conn.Inspect(cmd.Context())
			if err != nil {
				return err
			}
			if e.json {
				return printJSON(e.out, inv)
			}
			renderInventory(e.out, c, inv, showTables)
			return nil
		},
	}
	cmd.Flags().BoolVar(&showTables, "tables", false, "list every table")
	return cmd
}

func renderInventory(w io.Writer, c *connection.Connection, inv *database.Inventory, showTables bool) {
	fmt.Fprintf(w, "Connection  %s (%s)\n", c.Name, c.Type())
	fmt.Fprintf(w, "Server      %s %s  [%s]\n", inv.Flavor, inv.Version, inv.Version.Raw)
	if !inv.DatabaseExists {
		fmt.Fprintf(w, "Database    %s  (does not exist)\n", inv.Database)
	} else {
		fmt.Fprintf(w, "Database    %s  %s / %s\n", inv.Database, inv.Charset, inv.Collation)
		fmt.Fprintf(w, "Size        %s across %d tables\n", humanBytes(inv.TotalBytes()), len(inv.Tables))
		fmt.Fprintf(w, "Objects     %d views, %d triggers, %d procedures, %d functions, %d events, %d foreign keys\n",
			inv.Views, inv.Triggers, inv.Procedures, inv.Functions, inv.Events, inv.ForeignKeys)

		engines := map[string]int{}
		noKey := 0
		for _, t := range inv.Tables {
			engines[t.Engine]++
			if !t.HasPrimaryKey && !t.HasUniqueKey {
				noKey++
			}
		}
		var parts []string
		for k, v := range engines {
			parts = append(parts, fmt.Sprintf("%s ×%d", k, v))
		}
		sort.Strings(parts)
		fmt.Fprintf(w, "Engines     %s\n", strings.Join(parts, ", "))
		if noKey > 0 {
			fmt.Fprintf(w, "No key      %d table(s) without a primary or NOT NULL unique key\n", noKey)
		}
		fmt.Fprintf(w, "Collations  %s\n", strings.Join(inv.CollationsUsed, ", "))
	}
	b := inv.Binlog
	binlog := "off"
	if b.Enabled {
		binlog = fmt.Sprintf("on, format %s, row image %s", b.Format, b.RowImage)
		if b.GTIDMode != "" {
			binlog += ", gtid_mode " + b.GTIDMode
		}
	}
	fmt.Fprintf(w, "Binlog      %s\n", binlog)
	fmt.Fprintf(w, "Settings    max_connections %d, read_only %s, time_zone %s\n", inv.MaxConnections, yesNo(inv.ReadOnly), inv.TimeZone)
	privs := strings.Join(inv.Privileges, ", ")
	if privs == "" {
		privs = "(none visible)"
	}
	if inv.PrivilegesIncomplete {
		privs += "  (+ role privileges not shown)"
	}
	fmt.Fprintf(w, "Privileges  %s\n", privs)

	if showTables && len(inv.Tables) > 0 {
		fmt.Fprintln(w)
		tw := newTable(w)
		fmt.Fprintln(tw, "TABLE\tENGINE\tEST. ROWS\tDATA\tINDEX\tKEY")
		for _, t := range inv.Tables {
			key := "none"
			if t.HasPrimaryKey {
				key = "primary"
			} else if t.HasUniqueKey {
				key = "unique"
			}
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n", t.Name, t.Engine, t.EstimatedRows, humanBytes(t.DataBytes), humanBytes(t.IndexBytes), key)
		}
		tw.Flush()
	}
}
