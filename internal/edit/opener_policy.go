package edit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var dangerousEditExtensions = map[string]struct{}{
	".ade":               {},
	".adp":               {},
	".application":       {},
	".appref-ms":         {},
	".appx":              {},
	".bat":               {},
	".chm":               {},
	".cmd":               {},
	".com":               {},
	".cpl":               {},
	".diagcab":           {},
	".dll":               {},
	".exe":               {},
	".gadget":            {},
	".hta":               {},
	".inf":               {},
	".ins":               {},
	".isp":               {},
	".jar":               {},
	".js":                {},
	".jse":               {},
	".library-ms":        {},
	".lnk":               {},
	".mde":               {},
	".msc":               {},
	".msh":               {},
	".msh1":              {},
	".msh2":              {},
	".msi":               {},
	".msix":              {},
	".msp":               {},
	".msu":               {},
	".ocx":               {},
	".pif":               {},
	".ps1":               {},
	".ps1xml":            {},
	".ps2":               {},
	".ps2xml":            {},
	".psc1":              {},
	".psc2":              {},
	".psd1":              {},
	".psm1":              {},
	".reg":               {},
	".scf":               {},
	".scr":               {},
	".sct":               {},
	".searchconnector-ms": {},
	".settingcontent-ms": {},
	".shb":               {},
	".shs":               {},
	".sys":               {},
	".url":               {},
	".vb":                {},
	".vbe":               {},
	".vbs":               {},
	".vxd":               {},
	".website":           {},
	".ws":                {},
	".wsc":               {},
	".wsf":               {},
	".wsh":               {},
}

// isDangerousEditExtension reports whether path has an extension that Windows
// ShellExecuteW("open", ...) could execute or treat as an unsafe shell handler.
func isDangerousEditExtension(p string) bool {
	name := p
	if idx := strings.LastIndexAny(name, `/\`); idx >= 0 {
		name = name[idx+1:]
	}
	// Windows strips trailing dots and spaces when resolving file extensions.
	name = strings.TrimRight(name, ". ")
	if name == "" {
		return false
	}
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return false
	}
	ext := strings.ToLower(name[dot:])
	_, blocked := dangerousEditExtensions[ext]
	return blocked
}

// validateCustomEditorCmd validates a user-configured external editor executable path.
// It rejects control characters, UNC/network paths, relative paths, and non-.exe targets.
func validateCustomEditorCmd(editorCmd string) (string, error) {
	for _, r := range editorCmd {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("custom editor path contains control characters")
		}
	}

	trimmed := strings.TrimSpace(editorCmd)
	if trimmed == "" {
		return "", errors.New("custom editor path cannot be empty")
	}

	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, `\/`) || strings.HasPrefix(trimmed, `/\`) {
		return "", errors.New("UNC and network editor paths are not allowed")
	}

	if !isWindowsAbsoluteDrivePath(trimmed) && !(runtime.GOOS == "windows" && filepath.IsAbs(trimmed)) {
		return "", errors.New("custom editor path must be an absolute path")
	}

	base := trimmed
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	if len(base) <= len(".exe") || !strings.EqualFold(base[len(base)-len(".exe"):], ".exe") {
		return "", errors.New("custom editor path must end with .exe")
	}

	return trimmed, nil
}

func isWindowsAbsoluteDrivePath(p string) bool {
	if len(p) < 3 {
		return false
	}
	drive := p[0]
	isLetter := (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')
	return isLetter && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func windowsNotepadPath() string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	root = strings.TrimRight(root, `/\`)
	if root == "" {
		root = `C:\Windows`
	}
	return root + `\System32\notepad.exe`
}

// resolveEditorLaunchArgs selects wait flags for editors that normally detach or hand off
// to an existing GUI instance, returning the argument list and whether waiting on the process
// exit reliably reflects when the edited file tab/window closes.
func resolveEditorLaunchArgs(exePath, localPath string) (args []string, waitGuaranteed bool) {
	base := strings.TrimSpace(exePath)
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	switch strings.ToLower(base) {
	case "code.exe", "code-insiders.exe", "cursor.exe", "windsurf.exe", "codium.exe", "antigravity.exe":
		return []string{"--wait", localPath}, false
	case "sublime_text.exe":
		return []string{"-w", localPath}, false
	case "subl.exe":
		return []string{"-w", localPath}, true
	case "gvim.exe":
		return []string{"-f", localPath}, true
	default:
		return []string{localPath}, false
	}
}
