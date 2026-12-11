//go:build !no_ssh

// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
	"charm.land/wish/v2/bubbletea"
	"github.com/charmbracelet/x/ansi"
	cryptossh "golang.org/x/crypto/ssh"
)

func (s *Service) NewSSHServer(hostKey string) (*ssh.Server, error) {
	if s.terminal == nil {
		return nil, errors.New("configure protected accounts before enabling SSH")
	}
	options := []ssh.Option{
		wish.WithPublicKeyAuth(func(ctx ssh.Context, key ssh.PublicKey) bool {
			owner, _ := s.terminal.lookup(ctx, "key", cryptossh.FingerprintSHA256(key))
			v, ok := s.accountViewer(ctx.User())
			return ok && owner == v.accountKey()
		}),
		wish.WithIdleTimeout(15 * time.Minute),
		wish.WithMaxTimeout(2 * time.Hour),
		wish.WithMiddleware(bubbletea.Middleware(s.sshModel), s.sshSession),
	}
	key, err := readPrivateFile(hostKey, 64<<10)
	switch {
	case err == nil:
		options = append(options, wish.WithHostKeyPEM(key))
	case errors.Is(err, os.ErrNotExist):
		options = append(options, wish.WithHostKeyPath(hostKey))
	default:
		return nil, err
	}
	return wish.NewServer(options...)
}

// Only dashboard sessions are accepted. A connection without a terminal gets
// a single plain-text view, which is useful when piping ssh output.
func (s *Service) sshSession(next ssh.Handler) ssh.Handler {
	return func(session ssh.Session) {
		v, ok := s.accountViewer(session.User())
		if !ok || session.RawCommand() != "" {
			wish.Fatalln(session, "Open an Overlook dashboard with ssh USER@HOST.")
			return
		}
		conn, ok := session.Context().Value(ssh.ContextKeyConn).(io.Closer)
		if !ok || session.PublicKey() == nil {
			wish.Fatalln(session, "SSH authentication required.")
			return
		}
		untrack, err := s.terminal.track(session.Context(), v.accountKey(), cryptossh.FingerprintSHA256(session.PublicKey()), conn)
		if err != nil {
			wish.Fatalln(session, "This SSH key is no longer enrolled.")
			return
		}
		defer untrack()
		pty, _, hasTerminal := session.Pty()
		if !hasTerminal || pty.Term == "" || pty.Term == "dumb" {
			ctx, cancel := context.WithTimeout(session.Context(), 17*time.Second)
			defer cancel()
			d := s.viewDashboard(v)
			page, _ := findPage(d, "")
			data := s.readPage(ctx, v, d, page)
			_, _ = io.WriteString(session, (terminalStyle{width: 80}).page(data))
			return
		}
		next(session)
	}
}

func (s *Service) sshModel(session ssh.Session) (tea.Model, []tea.ProgramOption) {
	v, _ := s.accountViewer(session.User())
	pty, _, _ := session.Pty()
	return terminalModel{
		ctx: session.Context(), service: s, viewer: v, dashboard: s.viewDashboard(v),
		width: pty.Window.Width, height: pty.Window.Height,
		color: !hasNoColor(session.Environ()),
	}, nil
}

func hasNoColor(env []string) bool {
	for _, entry := range env {
		if strings.HasPrefix(entry, "NO_COLOR=") && entry != "NO_COLOR=" {
			return true
		}
	}
	return false
}

type terminalModel struct {
	ctx           context.Context
	service       *Service
	viewer        viewer
	dashboard     Dashboard
	page          int
	selected      int
	scroll        int
	width, height int
	color         bool
	generation    uint64
	data          *widgetData
	wrapped       []string
}

type terminalLoaded struct {
	generation uint64
	data       widgetData
}

func (m terminalModel) Init() tea.Cmd {
	return m.load()
}

func (m terminalModel) load() tea.Cmd {
	d := m.dashboard
	page := d.Pages[m.page]
	widgets := page.Widgets
	if len(widgets) == 0 {
		return nil
	}
	widget := widgets[m.selected]
	return func() tea.Msg {
		result := m.service.readWidget(m.ctx, m.viewer, d, page, widget, time.Now())
		return terminalLoaded{m.generation, result}
	}
}

func (m terminalModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case terminalLoaded:
		if msg.generation == m.generation {
			m.data = &msg.data
			m.reflow()
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.reflow()
		return m, nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		case "tab", "right":
			m.page = (m.page + 1) % len(m.dashboard.Pages)
			m.selected = 0
		case "shift+tab", "left":
			m.page = (m.page + len(m.dashboard.Pages) - 1) % len(m.dashboard.Pages)
			m.selected = 0
		case "down", "j":
			count := len(m.dashboard.Pages[m.page].Widgets)
			if count == 0 || m.selected == count-1 {
				return m, nil
			}
			m.selected++
		case "up", "k":
			if m.selected == 0 {
				return m, nil
			}
			m.selected--
		case "home", "end", "pgdown", "pgup", "space", " ", "backspace":
			step := max(1, m.height-4)
			switch msg.String() {
			case "home":
				m.scroll = 0
			case "end":
				m.scroll = m.lastLine()
			case "pgup", "backspace":
				m.scroll = max(0, m.scroll-step)
			default:
				m.scroll = min(m.lastLine(), m.scroll+step)
			}
			return m, nil
		case "c":
			m.color = !m.color
			m.reflow()
			return m, nil
		case "r":
			m.reload()
		default:
			return m, nil
		}
		m.generation++
		m.data, m.scroll, m.wrapped = nil, 0, nil
		return m, m.load()
	}
	return m, nil
}

func (m *terminalModel) reload() {
	oldPage := m.dashboard.Pages[m.page]
	oldSelected := m.selected
	next := m.service.viewDashboard(m.viewer)
	m.page, m.selected = 0, 0
	for index, page := range next.Pages {
		if page.ID != oldPage.ID {
			continue
		}
		m.page = index
		if len(oldPage.Widgets) != 0 {
			id := oldPage.Widgets[oldSelected].ID
			for index, widget := range page.Widgets {
				if widget.ID == id {
					m.selected = index
					break
				}
			}
		}
		break
	}
	m.dashboard = next
}

func (m terminalModel) layout() (terminalStyle, int) {
	width := min(240, max(1, m.width))
	sidebar := 0
	if width >= 80 && m.height >= 8 && len(m.dashboard.Pages[m.page].Widgets) > 1 {
		sidebar = min(26, width/3)
	}
	return terminalStyle{width: width, color: m.color, palette: m.dashboard.Palette, theme: m.dashboard.Theme}, sidebar
}

func (m terminalModel) lastLine() int {
	return max(0, len(m.wrapped)-max(1, m.height-3))
}

func (m *terminalModel) reflow() {
	if m.data == nil {
		return
	}
	style, sidebar := m.layout()
	style.width -= sidebar
	m.wrapped = strings.Split(style.widget(*m.data), "\n")
	m.scroll = min(m.scroll, m.lastLine())
}

func (m terminalModel) View() tea.View {
	style, sidebar := m.layout()
	width, height := style.width, max(1, m.height)
	page := m.dashboard.Pages[m.page]
	header := "Overlook  " + terminalText(page.Name, false)
	content := m.wrapped
	if content == nil {
		body := "This page has no widgets."
		if len(page.Widgets) > 0 {
			style.width -= sidebar
			body = style.title(page.Widgets[m.selected].Title) + "\nLoading..."
		}
		content = strings.Split(body, "\n")
	}
	label := "Tab: page  Up/Down: widget  PgUp/PgDn: scroll  r: refresh  c: color  q: quit"
	if width < 76 {
		label = "Tab: page  j/k: widget  r: reload  q: quit"
	}
	lines := []string{style.title(ansi.Truncate(header, width, ""))}
	if height > 2 {
		summary := m.positionLine()
		if last := m.lastLine(); last > 0 {
			summary = fmt.Sprintf("%d%%  %s", m.scroll*100/last, summary)
		}
		lines = append(lines, ansi.Truncate(summary, width, ""))
	}
	if height > len(lines)+1 {
		room := height - len(lines) - 1
		start := min(m.scroll, max(0, len(content)-room))
		content = content[start:min(start+room, len(content))]
		if sidebar > 0 {
			content = m.withWidgetList(page.Widgets, content, sidebar, room)
		}
		lines = append(lines, content...)
	}
	if height > len(lines) {
		lines = append(lines, ansi.Truncate(label, width, ""))
	}
	view := tea.NewView(strings.Join(lines, "\n"))
	view.AltScreen = true
	return view
}

func (m terminalModel) withWidgetList(widgets []Widget, content []string, width, rows int) []string {
	start := max(0, m.selected-rows+1)
	widgets = widgets[start:]
	lines := make([]string, min(rows, max(len(widgets), len(content))))
	for i := range lines {
		left := ""
		if i < len(widgets) {
			marker := "  "
			if i+start == m.selected {
				marker = "> "
			}
			left = ansi.Truncate(marker+terminalText(widgets[i].Title, false), width-2, "")
		}
		lines[i] = left
		if i < len(content) {
			lines[i] += strings.Repeat(" ", width-ansi.StringWidth(left)) + content[i]
		}
	}
	return lines
}

func (m terminalModel) positionLine() string {
	page := m.dashboard.Pages[m.page]
	result := "Page " + strconv.Itoa(m.page+1) + "/" + strconv.Itoa(len(m.dashboard.Pages))
	if len(page.Widgets) != 0 {
		result += "  Widget " + strconv.Itoa(m.selected+1) + "/" + strconv.Itoa(len(page.Widgets))
	}
	return result
}
