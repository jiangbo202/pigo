package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/model"
)

type clipboardImageResult struct {
	block model.Block
	err   error
}

func (m *screen) pasteImage() tea.Cmd {
	if m.readingClipboard {
		return nil
	}
	m.readingClipboard = true
	ctx := m.ctx
	return func() tea.Msg {
		block, err := clipboardImage(ctx)
		return clipboardImageResult{block: block, err: err}
	}
}

func (m *screen) finishImagePaste(result clipboardImageResult) tea.Cmd {
	m.readingClipboard = false
	if result.err != nil {
		return m.updateEditor(tea.KeyMsg{Type: tea.KeyCtrlV})
	}
	if m.cancel != nil || m.preferences != nil {
		return nil
	}
	if len(m.images) >= maxAttachmentImages {
		m.copyStatus = "At most two images per message"
		return nil
	}
	selection, err := m.run.Models.Lookup(m.model)
	if err != nil || !selection.Model.SupportsImages {
		m.copyStatus = "Choose a model that accepts images with /model"
		return nil
	}
	m.images = append(m.images, result.block)
	m.copyStatus = fmt.Sprintf("%d screenshot(s) attached · Ctrl+C clear draft", len(m.images))
	return nil
}

type openImageResult string

func (m *screen) openLatestImage() tea.Cmd {
	for i := len(m.log.chunks) - 1; i >= 0; i-- {
		if img := m.log.chunks[i].image; img != nil && img.Valid() {
			return m.openImage(img)
		}
	}
	return func() tea.Msg { return openImageResult("No image attachment in this conversation") }
}

func (m *screen) openImage(img *model.Image) tea.Cmd {
	if m.imagePreviewDir == "" {
		dir, err := os.MkdirTemp("", "pigo-image-*")
		if err != nil {
			return func() tea.Msg { return openImageResult("Could not prepare image preview") }
		}
		m.imagePreviewDir = dir
	}
	dir, parent := m.imagePreviewDir, m.ctx
	return func() tea.Msg {
		ext := ".png"
		if img.MediaType == "image/jpeg" {
			ext = ".jpg"
		}
		file, err := os.CreateTemp(dir, "attachment-*"+ext)
		if err != nil {
			return openImageResult("Could not prepare image preview")
		}
		_, writeErr := file.Write(img.Data)
		if closeErr := file.Close(); writeErr != nil || closeErr != nil {
			os.Remove(file.Name())
			return openImageResult("Could not prepare image preview")
		}
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.CommandContext(ctx, "/usr/bin/open", file.Name())
		case "windows":
			cmd = exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", file.Name())
		default:
			cmd = exec.CommandContext(ctx, "xdg-open", file.Name())
		}
		if err := cmd.Run(); err != nil {
			os.Remove(file.Name())
			return openImageResult("Could not open the system image viewer · /export to view in a browser")
		}
		return openImageResult("Opened latest image attachment")
	}
}
