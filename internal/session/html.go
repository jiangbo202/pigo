package session

import (
	"bytes"
	"fmt"
	"html/template"
	"io"

	"github.com/yuin/goldmark"
)

type htmlBlock struct {
	Text     string
	Label    string
	Image    template.URL
	Markdown template.HTML
}

type htmlMessage struct {
	Role     string
	Blocks   []htmlBlock
	Thinking string
}

var conversationHTML = template.Must(template.New("conversation").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'">
<title>{{.Title}}</title><style>
:root{color-scheme:light dark}body{font:16px/1.55 system-ui,sans-serif;max-width:860px;margin:3rem auto;padding:0 1.1rem}
header{margin-bottom:2rem}article{margin:1.25rem 0;padding:1rem 1.2rem;border:1px solid #8887;border-radius:8px}
h1,h2{line-height:1.25}h2{font-size:1rem;margin:0 0 .6rem}pre{white-space:pre-wrap;overflow-wrap:anywhere;margin:.5em 0}
img{display:block;max-width:100%;height:auto}summary{cursor:pointer}code{background:#8882}pre code{display:block;padding:.6em}
header section{margin-top:1rem}header dl{display:grid;grid-template-columns:auto 1fr;gap:.15rem .8rem;margin:.4rem 0}header dd{margin:0;font-variant-numeric:tabular-nums}
</style></head><body><header><h1>{{.Title}}</h1><div>{{.Workspace}}</div><small>{{.ID}}</small>
<section><h2>Session usage</h2><small>Totals include all branches.</small><dl>
{{with .Usage}}{{if .Recorded}}
<dt>Total tokens</dt><dd>{{.Total.TotalTokens}}</dd>
<dt>Input tokens (including cache)</dt><dd>{{.Total.InputTokens}}</dd>
<dt>Output tokens</dt><dd>{{.Total.OutputTokens}}</dd>
{{if .Total.CacheReported}}<dt>Cache read tokens</dt><dd>{{.Total.CacheReadTokens}}</dd>
<dt>Cache write tokens</dt><dd>{{.Total.CacheWriteTokens}}</dd>
{{else}}<dt>Cache tokens</dt><dd>unavailable</dd>{{end}}
{{else}}<dt>Tokens</dt><dd>unavailable</dd>{{end}}
<dt>Estimated token cost</dt><dd>{{.CostLabel}}</dd>{{end}}
</dl></section></header>
<main>{{range .Messages}}<article><h2>{{.Role}}</h2>
{{if .Thinking}}<details><summary>Thinking</summary><pre>{{.Thinking}}</pre></details>{{end}}
{{range .Blocks}}{{if .Image}}<figure><img src="{{.Image}}" alt="{{.Label}}"><figcaption>{{.Label}}</figcaption></figure>
{{else if .Markdown}}{{.Markdown}}{{else}}{{if .Label}}<strong>{{.Label}}</strong>{{end}}<pre>{{.Text}}</pre>{{end}}{{end}}</article>{{end}}</main></body></html>`))

// ExportHTML renders the selected branch, including its compacted history.
func (j *Journal) ExportHTML(w io.Writer) error {
	title := j.Name()
	if title == "" {
		title = "Pigo conversation"
	}
	data := struct {
		Title, Workspace, ID string
		Messages             []htmlMessage
		Usage                UsageSummary
	}{Title: title, Workspace: j.Header.Workspace, ID: j.Header.ID, Usage: j.UsageSummary()}
	for _, record := range j.ConversationRecords() {
		var row htmlMessage
		switch record.Kind {
		case User, Steering:
			row.Role = "You"
		case ExtensionMessage:
			row.Role = "Extension"
		case Assistant:
			row.Role = "Pigo"
		case BranchSummary:
			row.Role = "Branch summary"
			row.Blocks = append(row.Blocks, htmlBlock{Text: record.Value})
		case Shell:
			row.Role = "Shell"
			row.Blocks = append(row.Blocks, htmlBlock{Text: record.Value})
		case ToolResult:
			row.Role = record.ToolName
		default:
			continue
		}
		if record.Message != nil {
			row.Thinking = record.Message.Reasoning
			for _, block := range record.Message.Blocks {
				switch {
				case block.Image != nil && block.Image.Valid():
					row.Blocks = append(row.Blocks, htmlBlock{Label: block.Attachment, Image: template.URL(block.Image.DataURL())})
				case block.Call != nil:
					row.Blocks = append(row.Blocks, htmlBlock{Label: block.Call.Name, Text: string(block.Call.Arguments)})
				case record.Kind == Assistant && block.Value != "":
					var rendered bytes.Buffer
					if err := goldmark.Convert([]byte(block.Value), &rendered); err != nil {
						return err
					}
					// Goldmark's default renderer escapes or drops raw HTML and unsafe URLs.
					row.Blocks = append(row.Blocks, htmlBlock{Markdown: template.HTML(rendered.String())})
				default:
					row.Blocks = append(row.Blocks, htmlBlock{Label: block.Attachment, Text: block.Value})
				}
			}
		}
		if record.Outcome != nil {
			row.Blocks = append(row.Blocks, htmlBlock{Label: fmt.Sprint(record.Outcome.Status), Text: record.Outcome.Output})
			for _, image := range record.Outcome.Images {
				row.Blocks = append(row.Blocks, htmlBlock{Label: "Tool result image", Image: template.URL(image.DataURL())})
			}
		}
		data.Messages = append(data.Messages, row)
	}
	return conversationHTML.Execute(w, data)
}
