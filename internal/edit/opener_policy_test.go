package edit

import "testing"

func TestIsDangerousEditExtension(t *testing.T) {
	t.Parallel()

	requiredBlocked := []string{
		".exe", ".bat", ".cmd", ".com", ".msi", ".msp",
		".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh",
		".hta", ".lnk", ".scr", ".reg", ".ps1", ".psm1",
		".psd1", ".pif", ".cpl", ".msc", ".jar", ".inf",
		".url", ".scf", ".gadget", ".application", ".appref-ms",
		".ade", ".adp", ".chm", ".ins", ".isp", ".mde",
		".shb", ".vb", ".wsc",
	}

	for _, ext := range requiredBlocked {
		cases := []struct {
			name string
			path string
		}{
			{name: "lowercase_" + ext, path: `C:\temp\payload` + ext},
			{name: "uppercase_" + ext, path: `C:\temp\PAYLOAD` + toUpperASCII(ext)},
			{name: "trailing_dots_spaces_" + ext, path: `/tmp/edit/script` + ext + `. . `},
			{name: "double_ext_" + ext, path: `C:\temp\readme.txt` + ext},
			{name: "bare_dotfile_" + ext, path: ext},
		}
		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if !isDangerousEditExtension(tc.path) {
					t.Fatalf("isDangerousEditExtension(%q) = false, want true", tc.path)
				}
			})
		}
	}

	safeCases := []struct {
		name string
		path string
	}{
		{name: "txt", path: `C:\temp\notes.txt`},
		{name: "yaml", path: `/tmp/edit/config.yaml`},
		{name: "json", path: `C:\temp\settings.json`},
		{name: "md", path: `C:\temp\README.md`},
		{name: "go", path: `/tmp/edit/main.go`},
		{name: "safe_after_dangerous", path: `C:\temp\payload.exe.txt`},
		{name: "no_extension", path: `/tmp/edit/Makefile`},
		{name: "only_dots", path: `C:\temp\...`},
		{name: "empty", path: ``},
		{name: "trailing_slash", path: `C:\temp\evil.exe\`},
	}

	for _, tc := range safeCases {
		tc := tc
		t.Run("safe_"+tc.name, func(t *testing.T) {
			t.Parallel()
			if isDangerousEditExtension(tc.path) {
				t.Fatalf("isDangerousEditExtension(%q) = true, want false", tc.path)
			}
		})
	}
}

func TestValidateCustomEditorCmd(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "standard_windows_exe",
			input: `C:\Program Files\Notepad++\notepad++.exe`,
			want:  `C:\Program Files\Notepad++\notepad++.exe`,
		},
		{
			name:  "uppercase_exe_and_trimmed_spaces",
			input: `  D:\Tools\Code\CODE.EXE  `,
			want:  `D:\Tools\Code\CODE.EXE`,
		},
		{
			name:  "forward_slashes",
			input: `c:/Windows/System32/notepad.exe`,
			want:  `c:/Windows/System32/notepad.exe`,
		},
	}

	for _, tc := range validCases {
		tc := tc
		t.Run("valid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := validateCustomEditorCmd(tc.input)
			if err != nil {
				t.Fatalf("validateCustomEditorCmd(%q) unexpected error: %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("validateCustomEditorCmd(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}

	invalidCases := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ``},
		{name: "spaces_only", input: `   `},
		{name: "unc_backslash", input: `\\fileserver\share\editor.exe`},
		{name: "unc_forward_slash", input: `//fileserver/share/editor.exe`},
		{name: "unc_mixed_slash", input: `\/fileserver\share\editor.exe`},
		{name: "device_path", input: `\\?\C:\Windows\notepad.exe`},
		{name: "relative_bare", input: `notepad.exe`},
		{name: "relative_dot", input: `.\notepad.exe`},
		{name: "drive_relative", input: `C:notepad.exe`},
		{name: "root_relative_no_drive", input: `\Windows\notepad.exe`},
		{name: "unix_path", input: `/usr/bin/vim.exe`},
		{name: "non_exe_bat", input: `C:\tools\launch.bat`},
		{name: "non_exe_cmd", input: `C:\tools\launch.cmd`},
		{name: "non_exe_ps1", input: `C:\tools\launch.ps1`},
		{name: "args_after_exe", input: `C:\tools\code.exe --wait`},
		{name: "trailing_dot", input: `C:\tools\code.exe.`},
		{name: "empty_stem_exe", input: `C:\tools\.exe`},
		{name: "quoted_path", input: `"C:\Program Files\Notepad++\notepad++.exe"`},
		{name: "control_cr", input: "C:\\Windows\\notepad.exe\r"},
		{name: "control_lf", input: "C:\\Windows\\notepad.exe\n"},
		{name: "control_nul", input: "C:\\Windows\\notepad.exe\x00.txt"},
		{name: "control_tab", input: "\tC:\\Windows\\notepad.exe"},
	}

	for _, tc := range invalidCases {
		tc := tc
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := validateCustomEditorCmd(tc.input)
			if err == nil {
				t.Fatalf("validateCustomEditorCmd(%q) = %q, nil; want error", tc.input, got)
			}
		})
	}
}

func TestWindowsNotepadPath(t *testing.T) {
	t.Setenv("SystemRoot", "")
	if got := windowsNotepadPath(); got != `C:\Windows\System32\notepad.exe` {
		t.Fatalf("empty SystemRoot: got %q, want %q", got, `C:\Windows\System32\notepad.exe`)
	}

	t.Setenv("SystemRoot", `D:\WinNT\`)
	if got := windowsNotepadPath(); got != `D:\WinNT\System32\notepad.exe` {
		t.Fatalf("custom SystemRoot: got %q, want %q", got, `D:\WinNT\System32\notepad.exe`)
	}
}

func toUpperASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}

func TestResolveEditorLaunchArgs(t *testing.T) {
	t.Parallel()
	const file = `C:\temp\conf.yaml`
	cases := []struct {
		exe      string
		wantArgs []string
		wantWait bool
	}{
		{`C:\Users\dev\AppData\Local\Programs\Microsoft VS Code\Code.exe`, []string{"--wait", file}, false},
		{`C:\Program Files\Cursor\cursor.exe`, []string{"--wait", file}, false},
		{`C:\Program Files\Sublime Text\subl.exe`, []string{"-w", file}, true},
		{`C:\Program Files\Sublime Text\sublime_text.exe`, []string{"-w", file}, false},
		{`C:\Vim\vim90\gvim.exe`, []string{"-f", file}, true},
		{`C:\Program Files\Notepad++\notepad++.exe`, []string{file}, false},
		{`C:\Windows\System32\notepad.exe`, []string{file}, false},
	}
	for _, tc := range cases {
		args, waitGuaranteed := resolveEditorLaunchArgs(tc.exe, file)
		if waitGuaranteed != tc.wantWait {
			t.Fatalf("resolveEditorLaunchArgs(%q) waitGuaranteed = %v, want %v", tc.exe, waitGuaranteed, tc.wantWait)
		}
		if len(args) != len(tc.wantArgs) {
			t.Fatalf("resolveEditorLaunchArgs(%q) args = %v, want %v", tc.exe, args, tc.wantArgs)
		}
		for i := range args {
			if args[i] != tc.wantArgs[i] {
				t.Fatalf("resolveEditorLaunchArgs(%q) args[%d] = %q, want %q", tc.exe, i, args[i], tc.wantArgs[i])
			}
		}
	}
}
