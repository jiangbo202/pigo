package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jiangbo202/pigo/internal/model"
)

const (
	maxAttachmentText   = 128 << 10
	maxAttachmentImages = 2
	imageSuffix         = `\.(?:png|jpe?g|webp|gif|bmp)`
)

const (
	fileReferencePunctuation = "，．：；！？（）［］｛｝“”‘’…—。、「」『』《》【】"
	fileReferenceBoundary    = `[\s\p{Z}\x{85}\x{B}` + fileReferencePunctuation + `]`
	unquotedPathChar         = `(?:[^\s"'\\]|\\[^\r\n])`
	quotedPathChar           = `(?:[^"\\\r\n]|\\[^\r\n])`
)

var pathToken = regexp.MustCompile(`^@?(?:"` + quotedPathChar + `*"|'[^'\r\n]+'|` + unquotedPathChar + `+)`)
var imageExtension = regexp.MustCompile(`(?i)` + imageSuffix)
var spacedImagePath = regexp.MustCompile(`(?i)(?:^|\s)(@?(?:/|~/|\./)[^"';\r\n\\]+?` + imageSuffix + `)(?:\s|$)`)
var escapedPathChar = regexp.MustCompile(`\\(.)`)
var escapedQuotedPathChar = regexp.MustCompile(`\\(["\\])`)

type promptFileRef struct {
	name     string
	explicit bool
}

func (r promptFileRef) optional() bool {
	return !r.explicit && !strings.ContainsAny(r.name, "./\\")
}

func isImageFile(name string) bool {
	ext := filepath.Ext(name)
	return ext != "" && imageExtension.FindString(ext) == ext
}

func startsFileReference(value string, index int) bool {
	before, _ := utf8.DecodeLastRuneInString(value[:index])
	return index == 0 || unicode.IsSpace(before) || strings.ContainsRune(fileReferencePunctuation, before)
}

// A word like 看看，@目录/图片.png may look like a bare image path to the
// tokenizer. Let the marker start a reference while keeping embedded @ in
// actual paths such as ./目录，@备份/图片.png.
func containsProseReference(token string) bool {
	firstSegment, _, _ := strings.Cut(token, "/")
	for i, r := range firstSegment {
		// An ASCII space inside an unquoted token was already escaped.
		if r == '@' && i > 0 && firstSegment[i-1] >= utf8.RuneSelf && startsFileReference(firstSegment, i) {
			return true
		}
	}
	return false
}

func promptFileReferences(prompt string) []promptFileRef {
	if !strings.Contains(prompt, "@") && !imageExtension.MatchString(prompt) {
		return nil
	}
	var refs []promptFileRef
	var tokenImages []string
	end := 0
	for i, char := range prompt {
		if i < end {
			continue
		}
		if char == '@' {
			if !startsFileReference(prompt, i) {
				continue
			}
		} else if i != 0 && !strings.ContainsRune(" \t\n\f\r", rune(prompt[i-1])) {
			continue
		}
		token := pathToken.FindString(prompt[i:])
		if token == "" {
			continue
		}
		name, at := strings.CutPrefix(token, "@")
		quoted := len(name) >= 2 && (name[0] == '"' && name[len(name)-1] == '"' || name[0] == '\'' && name[len(name)-1] == '\'')
		if !at && !quoted && containsProseReference(token) {
			continue
		}
		end = i + len(token)
		if quoted {
			double := name[0] == '"'
			name = name[1 : len(name)-1]
			if double && at {
				name = escapedQuotedPathChar.ReplaceAllString(name, "$1")
			}
		} else {
			name = escapedPathChar.ReplaceAllString(name, "$1")
		}
		if strings.HasPrefix(name, "file://") {
			if u, err := url.Parse(name); err == nil && (u.Host == "" || u.Host == "localhost") && u.User == nil &&
				u.RawQuery == "" && u.Fragment == "" && strings.HasPrefix(u.Path, "/") {
				name = u.Path
			}
		}
		switch {
		case isImageFile(name) && !strings.Contains(name, "://") && (at || filepath.IsAbs(name) || strings.Contains(name, "/")):
			refs = append(refs, promptFileRef{name: name, explicit: true})
			tokenImages = append(tokenImages, name)
		case at && name != "":
			refs = append(refs, promptFileRef{name: name, explicit: quoted})
		}
	}
	// Terminal paste can insert an absolute path containing spaces without
	// quotes. Only accept this form when it doesn't overlap an already matched
	// image token, so two adjacent paths stay separate.
	for _, match := range spacedImagePath.FindAllStringSubmatch(prompt, -1) {
		name := strings.TrimPrefix(match[1], "@")
		if !strings.ContainsAny(name, " \t") {
			continue
		}
		overlap := slices.ContainsFunc(tokenImages, func(path string) bool {
			return strings.Contains(name, path)
		})
		if !overlap {
			for i := len(refs) - 1; i >= 0; i-- {
				if strings.HasPrefix(name, refs[i].name+" ") {
					refs = slices.Delete(refs, i, i+1)
				}
			}
			refs = append(refs, promptFileRef{name: name, explicit: true})
		}
	}
	return refs
}

func startsWithImagePath(line string) bool {
	if !strings.HasPrefix(line, "/") {
		return false
	}
	start := strings.TrimSuffix(strings.Fields(line)[0], "\\")
	for _, ref := range promptFileReferences(line) {
		if strings.HasPrefix(ref.name, "/") && isImageFile(ref.name) &&
			(strings.HasPrefix(line, ref.name) || strings.HasPrefix(ref.name, start)) {
			return true
		}
	}
	return false
}

func promptAttachments(cwd, prompt string, canSee bool, images []model.Block) ([]model.Block, error) {
	blocks := make([]model.Block, 0, 1+len(images))
	if strings.TrimSpace(prompt) != "" {
		blocks = append(blocks, model.Block{Value: prompt})
	} else if len(images) != 0 {
		blocks = append(blocks, model.Block{Value: "[Screenshot attached]"})
	}
	references := promptFileReferences(prompt)
	if len(references) > 32 {
		return nil, errors.New("too many file references in one message")
	}
	if len(references) != 0 {
		root, err := os.OpenRoot(cwd)
		if err != nil {
			return nil, errors.New("cannot open the workspace for file references")
		}
		defer root.Close()
		total := 0
		seen := map[string]bool{}
		for _, block := range images {
			if block.Image != nil && block.Attachment != "" {
				seen[filepath.Clean(block.Attachment)] = true
			}
		}
		for _, ref := range references {
			name := ref.name
			if isImageFile(name) && strings.HasPrefix(name, "~/") {
				home, err := os.UserHomeDir()
				if err != nil {
					return nil, errors.New("cannot resolve the home directory for this image")
				}
				name = filepath.Join(home, name[2:])
			}
			directoryRef := strings.HasSuffix(name, "/")
			name = filepath.Clean(name)
			if directoryRef && filepath.IsLocal(name) {
				if info, err := root.Stat(name); err == nil && info.IsDir() {
					continue
				}
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			entry, err := readPromptFile(root, name, maxAttachmentText-total)
			if err != nil {
				// Bare @mentions remain ordinary text when no file matches.
				if errors.Is(err, os.ErrNotExist) && ref.optional() {
					continue
				}
				return nil, fmt.Errorf("attach %q: %w", name, err)
			}
			if entry.Image != nil {
				if len(images) >= maxAttachmentImages {
					return nil, errors.New("attach at most two images per message")
				}
				images = append(slices.Clip(images), entry)
			} else {
				total += len(entry.Value)
				blocks = append(blocks, entry)
			}
		}
	}
	switch {
	case len(images) > maxAttachmentImages:
		return nil, errors.New("attach at most two images per message")
	case len(images) != 0 && !canSee:
		return nil, errors.New("the selected model does not accept images; choose a vision model with /model")
	default:
		return append(blocks, images...), nil
	}
}

func readPromptFile(root *os.Root, name string, remaining int) (model.Block, error) {
	isImage := isImageFile(name)
	var file *os.File
	var err error
	switch {
	case isImage && filepath.IsAbs(name):
		file, err = os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	case filepath.IsLocal(name) && name != ".":
		file, err = root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	default:
		return model.Block{}, errors.New("use a file inside the workspace")
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return model.Block{}, os.ErrNotExist
		}
		return model.Block{}, errors.New("cannot open this workspace file")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return model.Block{}, errors.New("only regular files can be attached")
	}
	limit := remaining
	if isImage {
		limit = model.MaxImageInputBytes
	}
	if limit <= 0 || info.Size() > int64(limit) {
		return model.Block{}, errors.New("attachment exceeds the size limit")
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(raw) > limit {
		return model.Block{}, errors.New("cannot read attachment within the size limit")
	}
	if isImage {
		return makeImage(name, raw)
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return model.Block{}, errors.New("attach a UTF-8 text file or a PNG, JPEG, WebP, GIF, or BMP image")
	}
	return model.Block{Attachment: name, Value: "\n\nAttached file " + name + ":\n" + string(raw)}, nil
}

func makeImage(name string, raw []byte) (model.Block, error) {
	img, err := model.NormalizeImage(raw)
	if err != nil {
		return model.Block{}, err
	}
	return model.Block{Attachment: name, Image: img}, nil
}

const maxWorkspacePaths = 25000

func skipWorkspaceEntry(entry fs.DirEntry) bool {
	return strings.ContainsAny(entry.Name(), "\r\n\t") ||
		(entry.IsDir() && slices.Contains([]string{".git", ".pigo", "node_modules", ".venv"}, entry.Name())) ||
		(!entry.IsDir() && !entry.Type().IsRegular())
}

func workspacePaths(ctx context.Context, cwd string) []string {
	paths := []string{}
	visited := 0
	_ = filepath.WalkDir(cwd, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if visited > maxWorkspacePaths || ctx.Err() != nil {
			return fs.SkipAll
		}
		if path == cwd {
			return nil
		}
		if skipWorkspaceEntry(entry) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err == nil && !strings.ContainsAny(rel, "\r\n\t") {
			rel = filepath.ToSlash(rel)
			if entry.IsDir() {
				rel += "/"
			}
			paths = append(paths, rel)
		}
		return nil
	})
	return paths
}

var errNoClipboardImage = errors.New("no PNG image in the clipboard; attach a screenshot file with @path")

func clipboardImage(parent context.Context) (model.Block, error) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		const script = `ObjC.import('AppKit')
let pb = $.NSPasteboard.generalPasteboard
let png = pb.dataForType($.NSPasteboardTypePNG)
if (!png || png.isNil()) {
  let tiff = pb.dataForType($.NSPasteboardTypeTIFF)
  if (!tiff || tiff.isNil()) throw Error('no image')
  png = $.NSBitmapImageRep.imageRepWithData(tiff).representationUsingTypeProperties(4, $({}))
}
ObjC.unwrap(png.base64EncodedStringWithOptions(0))`
		cmd = exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script)
	case os.Getenv("WAYLAND_DISPLAY") != "":
		cmd = exec.CommandContext(ctx, "wl-paste", "--no-newline", "--type", "image/png")
	default:
		cmd = exec.CommandContext(ctx, "xclip", "-selection", "clipboard", "-t", "image/png", "-o")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return model.Block{}, errNoClipboardImage
	}
	if err := cmd.Start(); err != nil {
		return model.Block{}, errNoClipboardImage
	}
	maxBytes := model.MaxImageInputBytes
	if runtime.GOOS == "darwin" {
		maxBytes = base64.StdEncoding.EncodedLen(model.MaxImageInputBytes) + 16
	}
	data, err := io.ReadAll(io.LimitReader(output, int64(maxBytes)+1))
	output.Close()
	waitErr := cmd.Wait()
	if err != nil || waitErr != nil || len(data) > maxBytes {
		return model.Block{}, errNoClipboardImage
	}
	if runtime.GOOS == "darwin" {
		data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err != nil {
			return model.Block{}, errNoClipboardImage
		}
	}
	return makeImage("Clipboard screenshot", data)
}
