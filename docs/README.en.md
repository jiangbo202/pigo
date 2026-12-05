# Pigo

[简体中文](../README.md) · English

Pigo is an AI agent toolkit written in Go, with a unified LLM interface, an agent loop, a terminal UI, and a coding agent CLI. It reads and edits project files, runs tests, and resumes work after you exit.

## Quick start

1. Download a prebuilt binary from a published GitHub Release. **No Go installation is required.** Release targets are macOS on Apple Silicon and Linux on x86-64. [GitHub Releases](https://github.com/jiangbo202/pigo/releases) · [Installation and checksum guide](install.en.md)
2. Run `pigo` from your project directory. Use `/login` to set up an API key or sign in with ChatGPT, then use `/model` to select a model.
3. Give it a task such as “Read this project, find its entry point, and explain how to run the tests.”

If you have Go, you can also use `go install`. [Install with Go or build from source](install.en.md#go-install)

## Features

- **Terminal workflow.** Stream Markdown, reference files, attach images, add instructions during a run, and queue the next task.
- **Resumable sessions.** Use `/resume` to continue and `/tree` to browse branches. Pigo supports context compaction and JSONL or HTML export.
- **Models and integrations.** Connect to hosted providers or compatible local endpoints. Integrate through the CLI, stdio RPC, or the Go SDK.

The Pigo CLI allows model-requested Bash commands by default. In interactive mode, built-in file editing tools ask for approval according to their own settings. [Usage and common commands (Chinese)](usage.md)

## Extensions

Pigo's extension packages are released separately. **Web Access** adds web search, and **Project Checks** provides a project-checking skill and report template. [pigo-extensions repository](https://github.com/jiangbo202/pigo-extensions)

Use `pigo package install` to install a local package directory or a GitHub Release. Installation activates the package by default. Tool authors can use Go, Python, or another language and communicate over **stdio JSONL v1**. [Install and develop extensions (Chinese)](extensions.md)

## Documentation

[Documentation index](README.md) · [Go SDK guide (Chinese, with Go examples)](sdk.md) · [Architecture and task flow](architecture.md) · [Contributing](development.md) · [Changelog](CHANGELOG.md)

Pigo is licensed under the MIT License. Its interaction design and architecture draw on Pi. [License](../LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md) · [Report a security issue](SECURITY.md)
