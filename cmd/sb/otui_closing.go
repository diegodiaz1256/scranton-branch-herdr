package main

// The Office view's closing time (internal/office/closing.go): a confirm,
// then the job (cmd_job.go) asks every agent to save its work and ACK and
// closes the office; herdr toasts show each ACK.

import (
	tea "github.com/charmbracelet/bubbletea"

	"scranton-branch-herdr/internal/hive"
	"scranton-branch-herdr/internal/office"
)

func (m *tuiModel) closingTime() tea.Cmd {
	if m.h == nil {
		m.status = "no office is open: O opens one"
		return nil
	}
	h := m.h
	if r := office.LoadClosing(h); r != nil {
		m.status = "closing time is under way: " + r.Progress()
		return nil
	}
	name := hive.Clean(h.Name(), 32)
	m.modal = newConfirm("Closing time", "Close office "+name+" gracefully? Every running agent is asked to commit its work in progress, write its notes and ACK; the office closes once all have answered or after "+office.ClosingTimeout(h).String()+".", func(m *tuiModel) tea.Cmd {
		m.status = "closing time: waiting for the agents' ACKs (toasts show the progress)"
		return m.run(func() statusMsg {
			return jobStatus(job{Do: "closing-time", Root: h.Root})
		})
	})
	m.modal.ok = "Closing time"
	return nil
}
