package cli

import (
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const minStreamingMarkdownBytes = 4 << 10

type streamingMarkdown struct {
	parser     parser.Parser
	source     string
	paragraphs map[int]*ast.Paragraph
}

func newTerminalMarkdownParser(options ...parser.Option) parser.Parser {
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(append(options, parser.WithAutoHeadingID())...),
	).Parser()
}

func (s *streamingMarkdown) parse(source string, reader text.Reader) ast.Node {
	if s.parser == nil {
		s.parser = newTerminalMarkdownParser(parser.WithInlineParsers(util.Prioritized(reuseParagraph{}, 0)))
	}
	ctx := parser.NewContext()
	if strings.HasPrefix(source, s.source) && len(s.paragraphs) != 0 {
		ctx.Set(paragraphCacheKey, &paragraphCache{blocks: s.paragraphs})
	}
	doc := s.parser.Parse(reader, parser.WithContext(ctx))
	s.source, s.paragraphs = "", nil
	if len(ctx.References()) == 0 {
		s.source = source
		s.paragraphs = make(map[int]*ast.Paragraph)
		for node := doc.FirstChild(); node != nil && node.NextSibling() != nil; node = node.NextSibling() {
			if paragraph, ok := node.(*ast.Paragraph); ok && paragraph.HasChildren() && paragraph.Lines().Len() != 0 && !hasMarkdownLink(paragraph) {
				s.paragraphs[paragraph.Lines().At(0).Start] = paragraph
			}
		}
	}
	return doc
}

func hasMarkdownLink(paragraph *ast.Paragraph) bool {
	// The terminal renderer rewrites links in place. Keep those nodes out of
	// the cache so it can resolve file destinations anew on the next render.
	hasLink := false
	_ = ast.Walk(paragraph, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if _, ok := node.(*ast.Link); ok {
			hasLink = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return hasLink
}

var paragraphCacheKey = parser.NewContextKey()

type paragraphCache struct {
	blocks  map[int]*ast.Paragraph
	checked bool
}

type reuseParagraph struct{}

func (reuseParagraph) Trigger() []byte {
	triggers := []byte{' '}
	for ch := byte(33); ch <= 126; ch++ {
		if util.IsPunct(ch) {
			triggers = append(triggers, ch)
		}
	}
	return triggers
}

func (reuseParagraph) Parse(parent ast.Node, reader text.Reader, ctx parser.Context) ast.Node {
	cache, _ := ctx.Get(paragraphCacheKey).(*paragraphCache)
	if cache == nil || len(cache.blocks) == 0 || parent.Kind() != ast.KindParagraph || parent.Parent().Kind() != ast.KindDocument {
		return nil
	}
	if !cache.checked {
		cache.checked = true
		// Goldmark has already parsed all blocks, so a new definition anywhere
		// in the document can invalidate an earlier paragraph's inline nodes.
		if len(ctx.References()) != 0 {
			cache.blocks = nil
			return nil
		}
	}
	lines := parent.Lines()
	line, position := reader.Position()
	if line != 0 || position != lines.At(0) {
		return nil
	}
	old := cache.blocks[position.Start]
	delete(cache.blocks, position.Start)
	if old == nil || !slices.Equal(lines.Sliced(0, lines.Len()), old.Lines().Sliced(0, old.Lines().Len())) {
		return nil
	}
	// The full block pass found identical source offsets. Transfer the previous
	// inline tree and consume the paragraph so Goldmark skips inline parsing.
	for range lines.Len() {
		reader.AdvanceLine()
	}
	last := old.LastChild()
	for old.FirstChild() != nil {
		child := old.FirstChild()
		old.RemoveChild(old, child)
		if child != last {
			parent.AppendChild(parent, child)
		}
	}
	return last
}
