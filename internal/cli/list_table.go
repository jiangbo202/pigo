package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/jiangbo202/pigo/internal/resources"
)

func (a App) listTableWidth() int {
	if !terminalWriter(a.Output) {
		return 0
	}
	width, _, err := term.GetSize(int(a.Output.(*os.File).Fd()))
	if err != nil || width < 1 {
		return 100
	}
	return width
}

func (a App) printListTable(width int, headers []string, rows [][]string, wrapOrder ...int) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(a.Output, "No entries.")
		return err
	}
	color := a.Env("NO_COLOR") == "" && a.Env("TERM") != "dumb"
	heading := func(value string) string {
		if color {
			return resources.Color(value, "bright-cyan")
		}
		return value
	}
	const gap = "  "
	widths := make([]int, len(headers))
	for i, label := range headers {
		widths[i] = ansi.StringWidth(label)
	}
	for _, row := range rows {
		for i, value := range row {
			row[i] = strings.Join(strings.Fields(terminalText(value)), " ")
			widths[i] = max(widths[i], ansi.StringWidth(row[i]))
		}
	}
	tableWidth := len(gap) * (len(headers) - 1)
	for _, size := range widths {
		tableWidth += size
	}
	for _, i := range wrapOrder {
		floor := max(ansi.StringWidth(headers[i]), min(16, widths[i]))
		shrink := min(max(0, tableWidth-width), widths[i]-floor)
		widths[i] -= shrink
		tableWidth -= shrink
	}

	var out strings.Builder
	if tableWidth > width {
		for i, row := range rows {
			if i != 0 {
				out.WriteByte('\n')
			}
			for j, value := range row {
				if value != "" {
					label := heading(headers[j])
					fmt.Fprintf(&out, "%s\n%s\n", label, ansi.Wrap(value, width, ""))
				}
			}
		}
	} else {
		cells := make([]string, len(headers))
		for i, title := range headers {
			cells[i] = heading(title)
		}
		writeListRow(&out, cells, widths, gap)
		for _, row := range rows {
			wrapped := make([][]string, len(row))
			height := 1
			for i, value := range row {
				wrapped[i] = strings.Split(ansi.Wrap(value, widths[i], ""), "\n")
				height = max(height, len(wrapped[i]))
			}
			for line := range height {
				for i, part := range wrapped {
					cells[i] = ""
					if line < len(part) {
						cells[i] = part[line]
					}
				}
				writeListRow(&out, cells, widths, gap)
			}
		}
	}
	_, err := fmt.Fprint(a.Output, out.String())
	return err
}

func writeListRow(out *strings.Builder, cells []string, widths []int, gap string) {
	last := len(cells) - 1
	for last > 0 && cells[last] == "" {
		last--
	}
	for i, cell := range cells[:last+1] {
		out.WriteString(cell)
		if i < last {
			out.WriteString(strings.Repeat(" ", max(0, widths[i]-ansi.StringWidth(cell))))
			out.WriteString(gap)
		}
	}
	out.WriteByte('\n')
}
