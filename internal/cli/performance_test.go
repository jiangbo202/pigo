package cli

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/resources"
)

func BenchmarkTerminalHistory(b *testing.B) {
	for _, mode := range []string{"fullscreen", "regular"} {
		b.Run(mode, func(b *testing.B) {
			m := newScreen(b.Context(), invocation{
				App:      App{Env: func(string) string { return "1" }},
				settings: config.Settings{TUIMode: mode},
			}, nil, resources.Theme{})
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			for i := range 64 {
				m.log.append(screenOutput{text: fmt.Sprintf("Review module %d\n", i), panel: userPanel})
				m.log.append(screenOutput{text: strings.Repeat("The **module** reads records and validates each request.\n\n", 25), markdown: true})
			}
			m.refresh(true)
			b.Run("view", func(b *testing.B) {
				_ = m.View()
				b.ReportAllocs()
				for b.Loop() {
					_ = m.View()
				}
			})
			b.Run("stream-refresh", func(b *testing.B) {
				last := len(m.log.chunks) - 1
				tail, size := m.log.chunks[last].text, m.log.size
				b.ReportAllocs()
				for b.Loop() {
					m.log.append(screenOutput{text: "A streamed token. ", markdown: true})
					m.refresh(true)
					_ = m.View()
					m.log.chunks[last].text, m.log.latestReply, m.log.size = tail, tail, size
				}
			})
		})
	}
}

func BenchmarkWorkspaceFileMatches(b *testing.B) {
	paths := make([]string, 25000)
	for i := range paths {
		paths[i] = fmt.Sprintf("packages/module-%05d/说明 file.go", i)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = fileMatches(paths, "说明")
	}
}

func BenchmarkChineseStreamRefresh(b *testing.B) {
	for _, mode := range []string{"fullscreen", "regular"} {
		b.Run(mode, func(b *testing.B) {
			const paragraph = "检查会话中的中文路径、工具输出和历史记录，保留原有换行以及 **Markdown 样式**。\n\n"
			const update = "补充验证结果，继续检查下一项。"
			m := newScreen(b.Context(), invocation{
				App:      App{Env: func(string) string { return "" }},
				settings: config.Settings{TUIMode: mode},
			}, nil, resources.Theme{})
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			for i := range 310 {
				m.log.append(screenOutput{text: fmt.Sprintf("第 %03d 轮，核对项目目录。\n", i), panel: userPanel})
				m.log.append(screenOutput{text: "工具结果，找到相关文件。\n", panel: commandOKPanel})
				m.log.append(screenOutput{text: strings.Repeat(paragraph, 3), markdown: true})
			}
			m.log.append(screenOutput{text: "继续检查当前任务。\n", panel: userPanel})
			m.log.append(screenOutput{text: strings.Repeat(paragraph, 8), markdown: true})
			last := len(m.log.chunks) - 1
			tail, size := m.log.chunks[last].text, m.log.size
			if size < 110<<10 || size+len(update) > screenScrollback {
				b.Fatalf("fixture size is %d bytes, want a long transcript just below the scrollback limit", size)
			}
			m.refresh(true)
			_ = m.View()
			b.ReportAllocs()
			for b.Loop() {
				m.Update(screenOutput{text: update, markdown: true})
				_ = m.View()
				m.log.chunks[last].text, m.log.latestReply, m.log.size = tail, tail, size
			}
		})
	}
}
