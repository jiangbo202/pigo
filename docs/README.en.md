# Pigo

[简体中文](../README.md) · English

Pigo is an AI agent toolkit written in Go, with a unified LLM interface, an agent loop, a terminal UI, and a coding agent CLI. It reads and edits project files, runs tests, and resumes work after you exit.

## Quick start

1. Download a prebuilt binary from a published GitHub Release. **No Go installation is required.** Release targets are macOS on Apple Silicon and Linux on x86-64. [GitHub Releases](https://github.com/jiangbo202/pigo/releases) · [Installation and checksum guide](install.en.md)
2. Run `pigo --permissions review` from your project directory to confirm file edits and shell commands as they come up. Use `/login` to set up an API key or sign in with ChatGPT, then use `/model` to select a model.
3. Give it a task such as “Read this project, find its entry point, and explain how to run the tests.”

If you have Go, you can also use `go install`. [Install with Go or build from source](install.en.md#go-install)

## Features

- **Terminal workflow.** Stream Markdown, reference files, attach images, add instructions during a run, and queue the next task.
- **Resumable sessions.** Use `/resume` to continue and `/tree` to browse branches. Pigo supports context compaction and JSONL or HTML export.
- **Reviewable edits.** Use `/changes` to list edits made by the built-in file tools and `/undo ID --apply` to restore one recorded change. Undo checks the file contents and permissions before restoring it. [Change review and undo (Chinese)](usage.md#审查和撤销改动)
- **Models and integrations.** Connect to hosted providers or compatible local endpoints. Integrate through the CLI, stdio RPC, or the Go SDK.
- **Local diagnostics.** Run `pigo doctor` to check configuration, model credential setup, session storage, and active packages. `pigo doctor --json` produces a report without local paths or credential values. [Local diagnostics (Chinese)](usage.md#本地诊断)

Pigo also provides `--permissions read-only` for local inspection and `--permissions isolated` for shell execution on Linux with Bubblewrap. Omit the profile to use your existing settings and CLI defaults. [Permission profiles (Chinese)](usage.md#权限档位)

## Working in the terminal

- **Find a file.** Type `@cfg` to find `config.go`. Pigo shows matches from the current directory first, then adds results from subdirectories in batches. Select an entry with ↑ or ↓ and press Enter or Tab to open a directory or insert a file. Your selection stays in place as results arrive.
- **Queue a message.** During a run, press Enter to add instructions or Alt+Enter to queue a follow-up. Messages with file references or images queue automatically. Pigo reads referenced files when it sends the message, including changes you saved while it was queued.
- **See where context changed.** After `/compact` or automatic compaction succeeds, a `Context compacted` marker shows where the model began using a summary of earlier messages. You can still read the originals and see the marker when you resume.
- **Recover after a disconnect.** If the terminal disconnects, Pigo cancels the task, stops the active Bash process group, and records the interruption. Start Pigo in the same project directory and use `/resume` to continue a saved session.

If you cancel an operation during a ChatGPT token refresh, Pigo waits for the refresh request to finish and saves any replacement credentials before returning. [Terminal guide (Chinese)](usage.md#在终端里工作) · [Recent changes (Chinese)](CHANGELOG.md#未发布)

## Extensions

Like Pi, Pigo distinguishes **packages** from **extensions**.

- A **package** is the unit of installation and distribution, defined by `package.json`. It can contain extensions, skills, prompt templates, or themes. Use `pigo package install` to install a local package directory or a GitHub Release. Installation activates the package by default.
- An **extension** is a runtime component that Pigo loads, defined by `extension.json`. Pi loads TypeScript or JavaScript extensions in-process and supports lifecycle hooks, custom commands, and UI. Pigo's executable tool extensions run as subprocesses that communicate with Pigo over **stdio JSONL v1** and can be written in Go, Python, or another language.

**Web Access** is a package that contains an extension exposing the `web-access__search` tool to the model. **Project Checks** is a package that provides a project-checking skill and report template. Both are published from a separate repository. [pigo-extensions repository](https://github.com/jiangbo202/pigo-extensions) · [Package install commands (Chinese)](extensions.md#安装扩展) · [Extension development (Chinese)](extensions.md#开发和分发)

**Subagents** is an optional package for read-only delegation and background workflows. Pigo's chat, built-in tools, sessions, and other extensions work independently of it. [Subagents setup](https://github.com/jiangbo202/pigo-extensions/tree/main/subagents)

**Pigo Memory** is an optional package for project notes, linked topics, and automatic session reviews. [Pigo Memory setup (Chinese)](extensions.md#pigo-memory-可选扩展)

## Documentation

[Documentation index](README.md) · [Go SDK guide (Chinese, with Go examples)](sdk.md) · [Architecture and task flow](architecture.md) · [Contributing](development.md) · [Changelog](CHANGELOG.md)

Pigo is licensed under the MIT License. Its interaction design and architecture draw on Pi. [License](../LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md) · [Report a security issue](SECURITY.md)
