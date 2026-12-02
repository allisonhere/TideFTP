package ui

import (
	"strings"

	"github.com/allisonhere/tideui"
	tea "github.com/charmbracelet/bubbletea"

	"tideftp/internal/domain"
	"tideftp/internal/session"
)

type commandID int

const (
	commandConnect commandID = iota
	commandDisconnect
	commandBrowseIdentity
	commandRefresh
	commandToggleHidden
	commandTheme
	commandSettings
	commandCheckUpdates
	commandUpload
	commandDownload
	commandMirror
	commandCancelTransfers
	commandResetLayout
	commandHelp
	commandNewFolder
	commandRename
	commandDelete
	commandEditFile
	commandPreviewFile
	commandCopyPath
	commandFilter
	commandSortKey
	commandSortReverse
	commandChmod
	commandBookmarks
	commandToggleBookmark
	commandTransferLab
	commandAbout
	commandChangelog
)

type paletteCommand struct {
	id    commandID
	title string
	hint  string
}

func (m *Model) openCommandPalette() {
	m.commandQuery = ""
	m.commandCursor = 0
	m.overlay = overlayCommandPalette
	m.setStatus("command palette")
}

func (m Model) paletteCommands() []paletteCommand {
	commands := []paletteCommand{
		{id: commandConnect, title: "Connect", hint: "pick a saved server or add one"},
		{id: commandRefresh, title: "Refresh", hint: "reload visible panes"},
		{id: commandNewFolder, title: "New folder", hint: "create folder in focused pane"},
		{id: commandToggleHidden, title: "Toggle hidden files", hint: "show or hide dotfiles"},
		{id: commandTheme, title: "Theme picker", hint: "choose color theme"},
		{id: commandSettings, title: "Settings", hint: "open app settings"},
		{id: commandCheckUpdates, title: "Check for updates", hint: "look for a newer TideFTP release"},
		{id: commandResetLayout, title: "Reset layout", hint: "restore pane sizes"},
		{id: commandHelp, title: "Help", hint: "show keyboard reference"},
		{id: commandAbout, title: "About TideFTP", hint: "version, credits and a note"},
		{id: commandChangelog, title: "Changelog", hint: "what's new in each release"},
	}
	if m.conn != nil {
		commands = append(commands, paletteCommand{id: commandDisconnect, title: "Disconnect", hint: "close current connection"})
	}
	if connectProtocols[m.connectForm.protocol] == "sftp" || m.target.Protocol == "sftp" || len(m.targets) == 0 {
		commands = append(commands, paletteCommand{id: commandBrowseIdentity, title: "Browse identity file", hint: "choose an SFTP key"})
	}
	if m.connected() && len(m.local.actionEntries()) > 0 {
		commands = append(commands, paletteCommand{id: commandUpload, title: "Upload selected", hint: "queue local selection"})
	}
	if m.connected() && len(m.remote.actionEntries()) > 0 {
		commands = append(commands, paletteCommand{id: commandDownload, title: "Download selected", hint: "queue remote selection"})
	}
	if _, ok := m.focusedPaneID(); ok && m.connected() {
		commands = append(commands, paletteCommand{id: commandMirror, title: "Mirror directory", hint: "sync changed files to the other pane, optionally prune"})
	}
	if hasCancelableTransfer(m.transfers) {
		commands = append(commands, paletteCommand{id: commandCancelTransfers, title: "Cancel active transfers", hint: "stop current work"})
	}
	if m.transferLab && m.connected() {
		commands = append(commands, paletteCommand{id: commandTransferLab, title: "Transfer Lab", hint: "run a deterministic test-transfer scenario"})
	}
	if pane := m.focusedFilePane(); pane != nil {
		commands = append(commands,
			paletteCommand{id: commandBookmarks, title: "Bookmarks", hint: "jump to a saved directory in this pane"},
			paletteCommand{id: commandToggleBookmark, title: "Bookmark this directory", hint: "add or remove the pane's current directory"},
			paletteCommand{id: commandFilter, title: "Filter listing", hint: "narrow the pane by glob or substring"},
			paletteCommand{id: commandSortKey, title: "Sort listing", hint: "cycle name / size / date / type"},
			paletteCommand{id: commandSortReverse, title: "Reverse sort", hint: "flip ascending / descending"},
		)
	}
	if pane := m.focusedFilePane(); pane != nil && len(pane.actionEntries()) > 0 {
		commands = append(commands,
			paletteCommand{id: commandRename, title: "Rename item", hint: "rename highlighted item"},
			paletteCommand{id: commandChmod, title: "Change permissions", hint: "chmod the selection or highlight"},
			paletteCommand{id: commandDelete, title: "Delete item(s)", hint: "delete selection or highlight"},
		)
		commands = append(commands, paletteCommand{id: commandCopyPath, title: "Copy path", hint: "copy selection's full path to the clipboard"})
		if entry, ok := pane.current(); ok && !entry.IsDir() && !isParentDirEntry(entry) {
			commands = append(commands,
				paletteCommand{id: commandEditFile, title: "Edit file", hint: "open in $EDITOR"},
				paletteCommand{id: commandPreviewFile, title: "Preview file", hint: "peek at the head as text or hex"},
			)
		}
	}
	return commands
}

func hasCancelableTransfer(transfers []domain.Transfer) bool {
	for _, transfer := range transfers {
		if transfer.Status == domain.Active || transfer.Status == domain.Queued {
			return true
		}
	}
	return false
}

func (m Model) filteredPaletteCommands() []paletteCommand {
	commands := m.paletteCommands()
	query := strings.ToLower(strings.TrimSpace(m.commandQuery))
	if query == "" {
		return commands
	}
	filtered := make([]paletteCommand, 0, len(commands))
	for _, command := range commands {
		haystack := strings.ToLower(command.title + " " + command.hint)
		if strings.Contains(haystack, query) {
			filtered = append(filtered, command)
		}
	}
	return filtered
}

func (m *Model) clampCommandCursor() {
	commands := m.filteredPaletteCommands()
	if len(commands) == 0 {
		m.commandCursor = 0
		return
	}
	m.commandCursor = min(max(0, m.commandCursor), len(commands)-1)
}

func (m *Model) handleCommandPaletteKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "ctrl+k":
		m.overlay = overlayNone
		m.setStatus("command palette closed")
	case "up":
		m.commandCursor--
		m.clampCommandCursor()
	case "down":
		m.commandCursor++
		m.clampCommandCursor()
	case "home":
		m.commandCursor = 0
	case "end":
		m.commandCursor = len(m.filteredPaletteCommands()) - 1
		m.clampCommandCursor()
	case "backspace":
		runes := []rune(m.commandQuery)
		if len(runes) > 0 {
			m.commandQuery = string(runes[:len(runes)-1])
			m.commandCursor = 0
		}
	case "ctrl+u":
		m.commandQuery = ""
		m.commandCursor = 0
	case "enter":
		commands := m.filteredPaletteCommands()
		if len(commands) == 0 {
			m.setError("no matching command")
			return nil
		}
		command := commands[m.commandCursor]
		m.overlay = overlayNone
		return m.runPaletteCommand(command.id)
	default:
		if text := inputText(msg.Runes); text != "" {
			m.commandQuery += text
			m.commandCursor = 0
			m.clampCommandCursor()
		}
	}
	return nil
}

func (m *Model) runPaletteCommand(id commandID) tea.Cmd {
	switch id {
	case commandConnect:
		return m.openConnections()
	case commandDisconnect:
		if m.conn != nil {
			return m.disconnect()
		}
		m.setError("not connected")
	case commandBrowseIdentity:
		// Browsing for a key edits the connected server's profile when it has
		// one; otherwise it starts a new connection.
		src := session.Target{Protocol: session.ProtocolSFTP}
		if idx := m.profileIndexOf(m.target); m.conn != nil && idx >= 0 {
			src = m.profiles[idx]
		}
		cmd := m.openConnectFormFor(src, connectFieldIdentity)
		m.focusConnectField(connectFieldIdentity)
		m.openConnectIdentityBrowser()
		return cmd
	case commandBookmarks:
		return m.openBookmarks()
	case commandTransferLab:
		m.openTransferLab()
	case commandToggleBookmark:
		return m.toggleBookmark()
	case commandRefresh:
		return m.refresh()
	case commandToggleHidden:
		return m.toggleHidden()
	case commandTheme:
		m.overlay = overlayTheme
		m.themePicker.Open(m.theme.Name)
	case commandSettings:
		m.overlay = overlaySettings
		m.settingsCursor = 0
	case commandCheckUpdates:
		m.update.state = updateChecking
		m.setStatus("checking for updates…")
		return m.checkForUpdatesCmd(true)
	case commandUpload:
		return m.queueUpload()
	case commandDownload:
		return m.queueDownload()
	case commandMirror:
		return m.startSync()
	case commandCancelTransfers:
		// Same precedence as the x key: a running delete goes first.
		if !m.cancelDeleteJob() {
			m.cancelActiveTransfers()
		}
	case commandResetLayout:
		m.fileSplit = tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: 0.5, Min: 0.25, Max: 0.75, Step: 0.03})
		m.bottomSplit = tideui.NewPaneRatio(tideui.PaneRatioOptions{Initial: 0.28, Min: 0.15, Max: 0.50, Step: 0.03})
		m.setStatus("layout reset")
		return m.persist()
	case commandHelp:
		m.openHelpOverlay()
	case commandAbout:
		return m.openAbout()
	case commandChangelog:
		m.openChangelog()
	case commandNewFolder:
		m.openMkdirPrompt()
	case commandRename:
		m.openRenamePrompt()
	case commandChmod:
		m.openChmodPrompt()
	case commandDelete:
		return m.openDeletePrompt()
	case commandEditFile:
		return m.startEdit()
	case commandPreviewFile:
		return m.startPreview()
	case commandCopyPath:
		return m.copySelectedPaths()
	case commandFilter:
		if pane := m.focusedFilePane(); pane != nil {
			pane.filtering = true
			m.setStatus("filter: type to narrow · enter accepts · esc clears")
		}
	case commandSortKey:
		m.cycleSortKey()
		return m.persist()
	case commandSortReverse:
		m.toggleSortDir()
		return m.persist()
	}
	return nil
}
