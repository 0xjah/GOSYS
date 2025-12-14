package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/process"
)

type SortMode int

const (
	SortByPID SortMode = iota
	SortByResource
)

var (
	titleStyle     = lipgloss.NewStyle().Bold(true).Reverse(true).Padding(0, 2)
	tabStyle       = lipgloss.NewStyle().Padding(0, 2)
	activeTabStyle = lipgloss.NewStyle().Bold(true).Underline(true).Padding(0, 2)
	labelStyle     = lipgloss.NewStyle().Bold(true)
	valueStyle     = lipgloss.NewStyle()
	sectionStyle   = lipgloss.NewStyle().Bold(true).Underline(true)
	helpStyle      = lipgloss.NewStyle().Italic(true)
	boxStyle       = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(1, 2)
	progressFilled = lipgloss.NewStyle().Reverse(true)
	progressEmpty  = lipgloss.NewStyle()
)

type sysInfo struct {
	hostname    string
	os          string
	platform    string
	uptime      uint64
	cpuPercent  float64
	memTotal    uint64
	memUsed     uint64
	memPercent  float64
	diskTotal   uint64
	diskUsed    uint64
	diskPercent float64
	width       int
	height      int
}

type tickMsg time.Time

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

type model struct {
	pid             int
	info            sysInfo
	proc            *process.Process
	procMem         float64
	procCPU         float64
	activeTab       int
	tabs            []string
	err             error
	width           int
	height          int
	allProcesses    []*process.Process
	viewAll         bool
	selectedProcIdx int
	scrollOffset    int
	copiedPID       int
	copiedTime      time.Time
	sortMode        SortMode
	killedPID       int
	killedTime      time.Time
	killError       string
}

func initialModel() model {
	pid := os.Getpid()
	proc, _ := process.NewProcess(int32(pid))

	// Fetch initial processes
	procs, _ := process.Processes()

	return model{
		pid:          pid,
		proc:         proc,
		activeTab:    0,
		tabs:         []string{"Process", "System", "CPU", "Memory", "Disk"},
		allProcesses: procs,
	}
}

func (m model) Init() tea.Cmd {
	return tickCmd()
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "p":
			if m.activeTab == 0 {
				m.viewAll = !m.viewAll
				m.selectedProcIdx = 0
				m.scrollOffset = 0
			}
		case "up", "k":
			if m.viewAll && m.activeTab == 0 && m.selectedProcIdx > 0 {
				m.selectedProcIdx--
				if m.selectedProcIdx < m.scrollOffset {
					m.scrollOffset = m.selectedProcIdx
				}
			}
		case "down", "j":
			if m.viewAll && m.activeTab == 0 && m.selectedProcIdx < len(m.allProcesses)-1 {
				m.selectedProcIdx++
				if m.selectedProcIdx >= m.scrollOffset+12 {
					m.scrollOffset = m.selectedProcIdx - 11
				}
			}
		case "c":
			if m.viewAll && m.activeTab == 0 && m.selectedProcIdx < len(m.allProcesses) {
				m.copiedPID = int(m.allProcesses[m.selectedProcIdx].Pid)
				m.copiedTime = time.Now()
				copyToClipboard(fmt.Sprintf("%d", m.copiedPID))
			}
		case "d":
			if m.viewAll && m.activeTab == 0 && m.selectedProcIdx < len(m.allProcesses) {
				// Get sorted processes to find the actual process to kill
				sortedProcs := m.getSortedProcesses()
				if m.selectedProcIdx < len(sortedProcs) {
					proc := sortedProcs[m.selectedProcIdx]
					pidToKill := int(proc.Pid)

					// Try to kill the process with SIGTERM first
					err := killProcess(pidToKill)
					if err == nil {
						m.killedPID = pidToKill
						m.killedTime = time.Now()
						m.killError = ""
						// Remove from allProcesses
						for i, p := range m.allProcesses {
							if p.Pid == proc.Pid {
								m.allProcesses = append(m.allProcesses[:i], m.allProcesses[i+1:]...)
								break
							}
						}
						if m.selectedProcIdx >= len(sortedProcs)-1 && m.selectedProcIdx > 0 {
							m.selectedProcIdx--
						}
					} else {
						m.killError = fmt.Sprintf("Failed to kill PID %d: %v", pidToKill, err)
						m.killedTime = time.Now()
					}
				}
			}
		case "s":
			if m.viewAll && m.activeTab == 0 {
				m.sortMode = SortByResource
				m.selectedProcIdx = 0
				m.scrollOffset = 0
			}
		case "S":
			if m.viewAll && m.activeTab == 0 {
				m.sortMode = SortByPID
				m.selectedProcIdx = 0
				m.scrollOffset = 0
			}
		case "tab", "right", "l":
			m.activeTab = (m.activeTab + 1) % len(m.tabs)
		case "shift+tab", "left", "h":
			m.activeTab = (m.activeTab - 1 + len(m.tabs)) % len(m.tabs)
		case "1":
			m.activeTab = 0
		case "2":
			m.activeTab = 1
		case "3":
			m.activeTab = 2
		case "4":
			m.activeTab = 3
		case "5":
			m.activeTab = 4
		}
	case tickMsg:
		m.updateInfo()
		return m, tickCmd()
	}
	return m, nil
}

func (m *model) updateInfo() {
	// Host info
	hostInfo, _ := host.Info()
	m.info.hostname = hostInfo.Hostname
	m.info.os = hostInfo.OS
	m.info.platform = hostInfo.Platform
	m.info.uptime = hostInfo.Uptime

	// CPU
	cpuPercents, _ := cpu.Percent(0, false)
	if len(cpuPercents) > 0 {
		m.info.cpuPercent = cpuPercents[0]
	}

	// Memory
	memInfo, _ := mem.VirtualMemory()
	m.info.memTotal = memInfo.Total
	m.info.memUsed = memInfo.Used
	m.info.memPercent = memInfo.UsedPercent

	// Disk
	diskInfo, _ := disk.Usage("/")
	m.info.diskTotal = diskInfo.Total
	m.info.diskUsed = diskInfo.Used
	m.info.diskPercent = diskInfo.UsedPercent

	// Process info
	if m.proc != nil {
		memInfo, _ := m.proc.MemoryPercent()
		m.procMem = float64(memInfo)

		cpuPercent, _ := m.proc.CPUPercent()
		m.procCPU = cpuPercent
	}

	// Get all processes
	procs, _ := process.Processes()
	m.allProcesses = procs
}

func (m *model) getSortedProcesses() []*process.Process {
	// Make a copy to avoid modifying the original list
	processes := make([]*process.Process, len(m.allProcesses))
	copy(processes, m.allProcesses)

	switch m.sortMode {
	case SortByResource:
		// Sort by CPU + Memory usage (descending - highest first)
		sort.Slice(processes, func(i, j int) bool {
			cpuI, _ := processes[i].CPUPercent()
			memI, _ := processes[i].MemoryPercent()
			totalI := cpuI + float64(memI)

			cpuJ, _ := processes[j].CPUPercent()
			memJ, _ := processes[j].MemoryPercent()
			totalJ := cpuJ + float64(memJ)

			return totalI > totalJ
		})
	case SortByPID:
		// Sort by PID (ascending - lower PID first)
		sort.Slice(processes, func(i, j int) bool {
			return processes[i].Pid < processes[j].Pid
		})
	}

	return processes
}

func (m *model) View() string {
	s := titleStyle.Render("SYSGO") + "\n\n"

	// Render tabs
	var tabs []string
	for i, t := range m.tabs {
		if i == m.activeTab {
			tabs = append(tabs, activeTabStyle.Render(t))
		} else {
			tabs = append(tabs, tabStyle.Render(t))
		}
	}
	s += lipgloss.JoinHorizontal(lipgloss.Top, tabs...) + "\n\n"

	// Render active tab content
	var content string
	switch m.activeTab {
	case 0:
		content = m.processView()
	case 1:
		content = m.systemView()
	case 2:
		content = m.cpuView()
	case 3:
		content = m.memoryView()
	case 4:
		content = m.diskView()
	}

	s += boxStyle.Render(content) + "\n\n"
	s += helpStyle.Render("tab/←→: switch tabs • 1-5: jump to tab • q: quit") + "\n"

	return lipgloss.Place(
		m.width,
		m.height,
		lipgloss.Center,
		lipgloss.Center,
		s,
	)

}

func (m *model) processView() string {
	if m.viewAll {
		return m.allProcessesView()
	}

	s := sectionStyle.Render("Current Process Information") + "\n\n"
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Process ID:"), valueStyle.Render(fmt.Sprintf("%d", m.pid)))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("CPU Usage:"), valueStyle.Render(fmt.Sprintf("%.2f%%", m.procCPU)))
	s += progressBar(m.procCPU, 40) + "\n\n"
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Memory Usage:"), valueStyle.Render(fmt.Sprintf("%.2f%%", m.procMem)))
	s += progressBar(m.procMem, 40) + "\n\n"
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Go Routines:"), valueStyle.Render(fmt.Sprintf("%d", runtime.NumGoroutine())))
	s += "\n" + helpStyle.Render("Press 'p' to view all processes")
	return s
}

func (m *model) allProcessesView() string {
	if len(m.allProcesses) == 0 {
		return sectionStyle.Render("All Processes") + "\n\n" + helpStyle.Render("No processes found. Press 'p' to go back")
	}

	// Get sorted processes
	sortedProcs := m.getSortedProcesses()

	s := sectionStyle.Render("All Processes")

	// Show current sort mode
	sortLabel := ""
	switch m.sortMode {
	case SortByPID:
		sortLabel = " [Sorted by PID]"
	case SortByResource:
		sortLabel = " [Sorted by CPU+Memory]"
	}
	s += sortLabel + "\n\n"

	s += labelStyle.Render("PID") + "       " + labelStyle.Render("Name") + "                    " + labelStyle.Render("CPU %") + "   " + labelStyle.Render("Mem %") + "\n"
	s += "─────────────────────────────────────────────────────────────────────────\n"

	visibleCount := 12
	endIdx := m.scrollOffset + visibleCount
	if endIdx > len(sortedProcs) {
		endIdx = len(sortedProcs)
	}

	for i := m.scrollOffset; i < endIdx; i++ {
		proc := sortedProcs[i]
		name, _ := proc.Name()
		cpu, _ := proc.CPUPercent()
		mem, _ := proc.MemoryPercent()

		// Truncate name if too long
		if len(name) > 25 {
			name = name[:25]
		}

		line := fmt.Sprintf("%-10d%-26s%-8.1f%-8.1f\n", proc.Pid, name, cpu, mem)

		// Highlight selected process
		if i == m.selectedProcIdx {
			line = progressFilled.Render(line)
		}

		s += line
	}

	// Show scroll indicator
	if endIdx < len(sortedProcs) {
		s += fmt.Sprintf("\n↓ %d more processes below\n", len(sortedProcs)-endIdx)
	}
	if m.scrollOffset > 0 {
		s += fmt.Sprintf("↑ %d processes above\n", m.scrollOffset)
	}

	// Show copied status
	if m.copiedPID != 0 && time.Since(m.copiedTime) < 2*time.Second {
		s += fmt.Sprintf("\n✓ PID %d copied to clipboard!", m.copiedPID)
	}

	// Show kill status
	if m.killedPID != 0 && time.Since(m.killedTime) < 2*time.Second {
		if m.killError == "" {
			s += fmt.Sprintf("\n✓ PID %d killed successfully!", m.killedPID)
		} else {
			s += fmt.Sprintf("\n✗ %s", m.killError)
		}
	}

	s += "\n" + helpStyle.Render("↑↓/jk: select • c: copy • d: kill • s: sort by resource • S: sort by PID • p: back")
	return s
}

func (m *model) systemView() string {
	s := sectionStyle.Render("System Information") + "\n\n"
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Hostname:"), valueStyle.Render(m.info.hostname))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Operating System:"), valueStyle.Render(m.info.os))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Platform:"), valueStyle.Render(m.info.platform))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Architecture:"), valueStyle.Render(runtime.GOARCH))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Go Version:"), valueStyle.Render(runtime.Version()))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("System Uptime:"), valueStyle.Render(formatUptime(m.info.uptime)))
	return s
}

func (m *model) cpuView() string {
	s := sectionStyle.Render("CPU Information") + "\n\n"
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("CPU Cores:"), valueStyle.Render(fmt.Sprintf("%d", runtime.NumCPU())))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Current Usage:"), valueStyle.Render(fmt.Sprintf("%.2f%%", m.info.cpuPercent)))
	s += progressBar(m.info.cpuPercent, 40) + "\n\n"

	// Get per-core CPU usage
	perCore, _ := cpu.Percent(0, true)
	if len(perCore) > 0 {
		s += labelStyle.Render("Per-Core Usage:") + "\n"
		for i, usage := range perCore {
			s += fmt.Sprintf("  Core %d: %s %s\n", i, valueStyle.Render(fmt.Sprintf("%.1f%%", usage)), miniProgressBar(usage, 20))
		}
	}
	return s
}

func (m *model) memoryView() string {
	s := sectionStyle.Render("Memory Information") + "\n\n"
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Total Memory:"), valueStyle.Render(formatBytes(m.info.memTotal)))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Used Memory:"), valueStyle.Render(formatBytes(m.info.memUsed)))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Free Memory:"), valueStyle.Render(formatBytes(m.info.memTotal-m.info.memUsed)))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Usage Percent:"), valueStyle.Render(fmt.Sprintf("%.2f%%", m.info.memPercent)))
	s += progressBar(m.info.memPercent, 40) + "\n"
	return s
}

func (m *model) diskView() string {
	s := sectionStyle.Render("Disk Information") + "\n\n"
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Total Disk:"), valueStyle.Render(formatBytes(m.info.diskTotal)))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Used Disk:"), valueStyle.Render(formatBytes(m.info.diskUsed)))
	s += fmt.Sprintf("%s %s\n\n", labelStyle.Render("Free Disk:"), valueStyle.Render(formatBytes(m.info.diskTotal-m.info.diskUsed)))
	s += fmt.Sprintf("%s %s\n", labelStyle.Render("Usage Percent:"), valueStyle.Render(fmt.Sprintf("%.2f%%", m.info.diskPercent)))
	s += progressBar(m.info.diskPercent, 40) + "\n"
	return s
}

func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := uint64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func formatUptime(seconds uint64) string {
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	mins := (seconds % 3600) / 60

	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, hours, mins)
	} else if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

var blocks = []string{" ", "▏", "▎", "▍", "▌", "▋", "▊", "▉", "█"}

func progressBar(percent float64, width int) string {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}

	total := percent / 100 * float64(width)
	full := int(total)
	frac := total - float64(full)
	part := int(frac * 8)

	bar := ""
	for i := 0; i < width; i++ {
		switch {
		case i < full:
			bar += progressFilled.Render("█")
		case i == full && part > 0:
			bar += progressFilled.Render(blocks[part])
		default:
			bar += progressEmpty.Render(" ")
		}
	}
	return bar
}

func miniProgressBar(percent float64, width int) string {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}

	total := percent / 100 * float64(width)
	full := int(total)
	frac := total - float64(full)
	part := int(frac * 8)

	bar := ""
	for i := 0; i < width; i++ {
		switch {
		case i < full:
			bar += "█"
		case i == full && part > 0:
			bar += blocks[part]
		default:
			bar += " "
		}
	}
	return bar
}

func copyToClipboard(text string) error {
	cmd := exec.Command("pbcopy")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	if _, err := fmt.Fprint(stdin, text); err != nil {
		return err
	}

	if err := stdin.Close(); err != nil {
		return err
	}

	return cmd.Wait()
}

func killProcess(pid int) error {
	// First try SIGTERM (graceful shutdown)
	err := syscall.Kill(pid, syscall.SIGTERM)
	if err == nil {
		return nil
	}
	
	// If SIGTERM fails, try SIGKILL (forceful kill)
	err = syscall.Kill(pid, syscall.SIGKILL)
	if err == nil {
		return nil
	}
	
	return err
}

func main() {
	m := initialModel()
	p := tea.NewProgram(&m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Error: %v", err)
		os.Exit(1)
	}
}
