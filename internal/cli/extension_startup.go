package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jiangbo202/pigo/internal/resources"
)

func extensionStartup(catalog resources.Catalog, allowed []string, accent string, color bool) string {
	var enabled, updates []string
	for _, pkg := range catalog.Packages {
		enabled = append(enabled, fmt.Sprintf("%s@%s  ·  %s", pkg.ID, pkg.Version, pkg.Scope))
		if pkg.NewerVersion != "" {
			updates = append(updates, fmt.Sprintf("%s  %s → %s  ·  %s", pkg.ID, pkg.Version, pkg.NewerVersion, pkg.Scope))
		}
	}
	var authorized, needsAuthorization []string
	for _, item := range catalog.Items {
		if item.Kind != "extensions" {
			continue
		}
		label := item.Name + "  ·  " + item.Origin
		if item.AutoStart {
			authorized = append(authorized, label+"  ·  automatic loading enabled")
		} else if slices.Contains(allowed, item.Name) {
			authorized = append(authorized, label)
		} else {
			needsAuthorization = append(needsAuthorization, label+"  ·  start with --allow-extension "+item.Name)
		}
	}
	var output strings.Builder
	section := func(title, headingColor string, entries []string) {
		if len(entries) == 0 {
			return
		}
		if color {
			title = resources.Color(title, headingColor)
		}
		fmt.Fprintln(&output, "\n"+title)
		const maxEntries = 8
		for _, entry := range entries[:min(maxEntries, len(entries))] {
			fmt.Fprintln(&output, "  "+terminalText(entry))
		}
		if len(entries) > maxEntries {
			fmt.Fprintf(&output, "  … %d more\n", len(entries)-maxEntries)
		}
	}
	section("Active packages", accent, enabled)
	section("Tool extensions authorized for this launch", accent, authorized)
	section("Tool extensions awaiting authorization", "yellow", needsAuthorization)
	section("Newer versions installed locally", "yellow", updates)
	if len(updates) > 0 {
		fmt.Fprintln(&output, "  Switch with package enable ID@VERSION. For a project package, run it in that project with --local.")
	}
	return output.String()
}
