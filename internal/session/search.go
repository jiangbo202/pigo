package session

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

type SearchHit struct {
	SessionID string
	MessageID string
	Kind      Kind
	Excerpt   string
}

// Search scans the supplied session list in order, newest messages first within
// each active branch. Reading never locks or repairs a journal.
func Search(ctx context.Context, items []Item, query string, limit int) ([]SearchHit, int) {
	query = strings.Join(strings.Fields(query), " ")
	if query == "" || limit <= 0 {
		return nil, 0
	}
	match := regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	var hits []SearchHit
	skipped := 0
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		journal, err := readSearchJournal(ctx, item)
		if err != nil {
			skipped++
			continue
		}
		for _, record := range slices.Backward(journal.ConversationRecords()) {
			if ctx.Err() != nil {
				break
			}
			if excerpt := searchExcerpt(record, match); excerpt != "" {
				hits = append(hits, SearchHit{journal.Header.ID, record.ID, record.Kind, excerpt})
				if len(hits) == limit {
					return hits, skipped
				}
			}
		}
	}
	return hits, skipped
}

func readSearchJournal(ctx context.Context, item Item) (*Journal, error) {
	file, err := os.OpenFile(item.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !privateJournal(info) {
		return nil, os.ErrPermission
	}
	journal, err := load(ctx, file, item.Header.ID, false)
	if err == nil && journal.Header.Workspace != item.Header.Workspace {
		return nil, os.ErrPermission
	}
	return journal, err
}

func searchExcerpt(record Record, match *regexp.Regexp) string {
	switch record.Kind {
	case User, Steering, Assistant, ExtensionMessage:
		for _, block := range record.Message.Blocks {
			if excerpt := matchingExcerpt(block.Attachment, match); excerpt != "" {
				return excerpt
			}
			if excerpt := matchingExcerpt(block.Value, match); excerpt != "" {
				return excerpt
			}
		}
	case Shell, BranchSummary:
		if excerpt := matchingExcerpt(record.Value, match); excerpt != "" {
			return excerpt
		}
		fallthrough
	case ToolResult:
		if record.Outcome != nil {
			return matchingExcerpt(record.Outcome.Output, match)
		}
	}
	return ""
}

func matchingExcerpt(value string, match *regexp.Regexp) string {
	value = strings.Join(strings.Fields(value), " ")
	span := match.FindStringIndex(value)
	if span == nil {
		return ""
	}
	start, end := span[0], span[1]
	for range 12 {
		_, size := utf8.DecodeLastRuneInString(value[:start])
		start -= size
	}
	for range 40 {
		_, size := utf8.DecodeRuneInString(value[end:])
		end += size
	}
	excerpt := value[start:end]
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if end < len(value) {
		excerpt += "…"
	}
	return excerpt
}
