package guard

// Ported from test/shell-written-paths.test.cjs, test/shell-written-vars.test.cjs,
// test/shell-written-agy.test.cjs, the written-files part of
// test/agent-steps.test.cjs, and test/hooks-written-files.test.cjs (there the
// files went through HookServer; here CallWrittenFiles is called with the
// cwd the hook server passes: the payload's cwd, else the agent's folder).

import "testing"

// ─── shell-written-paths ────────────────────────────────────────────────────

func TestShellWrittenRedirectsCopiesDeletesSed(t *testing.T) {
	wantList(t, ShellWrittenPaths(`echo "a > b" >> research/x.md`), []string{"research/x.md"}, "append")
	wantList(t, ShellWrittenPaths("printf x > research/y.md && cat a | tee -a research/z.md"), []string{"research/y.md", "research/z.md"}, "tee")
	wantList(t, ShellWrittenPaths("cp draft.md research/final.md; mv old.md research/new.md"), []string{"research/final.md", "old.md", "research/new.md"}, "cp/mv")
	wantList(t, ShellWrittenPaths("sed -i 's/a/b/' research/r.md"), []string{"research/r.md"}, "sed -i")
	wantList(t, ShellWrittenPaths("perl -i -pe 's/a/b/' research/p.md"), []string{"research/p.md"}, "perl -i")
	wantList(t, ShellWrittenPaths("touch research/t.md && rm research/gone.md"), []string{"research/t.md", "research/gone.md"}, "touch/rm")
}

func TestShellWrittenHeredocsNestedCd(t *testing.T) {
	wantList(t, ShellWrittenPaths("cat > research/h.md <<'EOF'\n# not > a/redirect\nEOF"), []string{"research/h.md"}, "heredoc")
	wantList(t, ShellWrittenPaths(`bash -lc "echo x > research/n.md"`), []string{"research/n.md"}, "bash -lc")
	wantList(t, ShellWrittenPaths("cd hive && echo x >> research/c.md"), []string{"hive/research/c.md"}, "cd")
	wantList(t, ShellWrittenPaths("(cd /tmp && echo x > a.md); echo y > b.md"), []string{"/tmp/a.md", "b.md"}, "subshell cd")
}

func TestShellWrittenNotReadsFoldersSinksVars(t *testing.T) {
	wantList(t, ShellWrittenPaths("cat research/x.md 2>&1 | grep a > /dev/null"), []string{}, "reads/sinks")
	wantList(t, ShellWrittenPaths("mkdir -p research/new && chmod 644 research/x.md"), []string{}, "folders/permissions")
	wantList(t, ShellWrittenPaths(`echo x > "$OUT"; echo y > %TEMP%\z.md`), []string{}, "variables")
}

func TestCallWrittenFilesAbsolute(t *testing.T) {
	bash := cmdIn
	wantList(t, CallWrittenFiles("Bash", bash("echo x >> hive/research/a.md"), "/home/u/office"), []string{"/home/u/office/hive/research/a.md"}, "linux")
	wantList(t, CallWrittenFiles("Bash", bash("echo x >> ../research/a.md"), "/home/u/office/hive/agents"), []string{"/home/u/office/hive/research/a.md"}, "linux ..")
	wantList(t, CallWrittenFiles("write", m("path", "research/a.md"), `C:\My Office\hive`), []string{`C:\My Office\hive\research\a.md`}, "windows")
	wantList(t, CallWrittenFiles("edit", m("path", "research/a.md"), `\\wsl.localhost\Ubuntu\home\u\office\hive`), []string{`\\wsl.localhost\Ubuntu\home\u\office\hive\research\a.md`}, "wsl share")
	wantList(t, CallWrittenFiles("Write", m("file_path", "/home/u/office/hive/research/a.md"), ""), []string{"/home/u/office/hive/research/a.md"}, "absolute, no cwd")
	wantList(t, CallWrittenFiles("Bash", bash("echo x > ~/a.md; echo y > b.md"), ""), []string{}, "no folder known, no home: nothing guessed")
	wantList(t, CallWrittenFiles("Read", m("file_path", "/x/a.md"), "/x"), []string{}, "read")
}

// ─── shell-written-vars ─────────────────────────────────────────────────────

func TestRecordedGodCallWritesReport(t *testing.T) {
	office := "/home/zeroge/offices/e2e-final-1025"
	command := "cd " + office + "/wordfreq; sed -i 's#node --test test/\"#node --test\"#' package.json; npm test 2>&1 | grep -E '^ℹ (tests|pass|fail)'\n" +
		"H=../hive; mkdir -p $H/research/WF-1\n" +
		"cat > $H/research/WF-1/summary.html <<'E'\n<!doctype html><html><body><h1>wordfreq</h1></body></html>\nE\n" +
		"cd $H && pwd && ls research/WF-1/summary.html"
	wantList(t, CallWrittenFiles("Bash", cmdIn(command), office+"/hive/agents/god"), []string{
		office + "/wordfreq/package.json",
		office + "/hive/research/WF-1/summary.html",
	}, "recorded god call")
}

func TestShellWrittenVariablesSetOnLine(t *testing.T) {
	wantList(t, ShellWrittenPaths("R=research; echo x > $R/a.md"), []string{"research/a.md"}, "plain")
	wantList(t, ShellWrittenPaths(`R="research/q 1"; echo x > "$R/a.md"`), []string{"research/q 1/a.md"}, "quoted")
	wantList(t, ShellWrittenPaths("export R=/tmp/out && echo x >> $R/b.md"), []string{"/tmp/out/b.md"}, "exported")
	wantList(t, ShellWrittenPaths("cd /x/y && D=../z; touch $D/c.md"), []string{"/x/z/c.md"}, "after cd")
}

func TestShellWrittenUnsetVariableLeftOut(t *testing.T) {
	wantList(t, ShellWrittenPaths(`cd /x && echo x > $OUT/a.md; echo y > "$HOME/b.md"`), []string{}, "unset vars")
	wantList(t, CallWrittenFiles("Bash", cmdIn("cd /x && echo x > $OUT/a.md"), "/w"), []string{}, "unset var after cd")
}

// ─── shell-written-agy ──────────────────────────────────────────────────────

func TestAgyRunCommandWrites(t *testing.T) {
	project := "/home/zeroge/offices/e2e-final-1025/wordfreq"
	wantList(t, CallWrittenFiles("run_command", m("CommandLine", `echo "# Notes" > research/notes.md`, "WaitMsBeforeAsync", float64(5000)), "/home/zeroge/offices/e2e-final-1025/hive"),
		[]string{"/home/zeroge/offices/e2e-final-1025/hive/research/notes.md"}, "agy report")
	wantList(t, CallWrittenFiles("run_command", m("CommandLine", "cd "+project+" && sed -i 's/a/b/' README.md", "toolSummary", "Edit README"), project),
		[]string{project + "/README.md"}, "agy sed -i")
	wantList(t, CallWrittenFiles("run_command", m("CommandLine", "cd "+project+" && npm test"), project), []string{}, "agy writes nothing")
}

// ─── agent-steps: written files, for every CLI ──────────────────────────────

func TestWrittenPathsOfEveryCLI(t *testing.T) {
	wantList(t, WrittenPathsOf("Write", m("file_path", "/r/a.md", "content", "x")), []string{"/r/a.md"}, "Claude")
	wantList(t, WrittenPathsOf("write_to_file", m("TargetFile", "/r/b.md", "CodeContent", "x")), []string{"/r/b.md"}, "Antigravity")
	wantList(t, WrittenPathsOf("replace_file_content", m("TargetFile", "/r/b.md")), []string{"/r/b.md"}, "Antigravity replace")
	wantList(t, WrittenPathsOf("write_file", m("file_path", "/r/c.md", "content", "x")), []string{"/r/c.md"}, "Gemini CLI")
	wantList(t, WrittenPathsOf("write", m("filePath", "/r/d.md", "content", "x")), []string{"/r/d.md"}, "OpenCode")
	wantList(t, WrittenPathsOf("edit", m("path", "notes/e.md", "oldText", "a", "newText", "b")), []string{"notes/e.md"}, "Pi")
}

func TestWrittenPathsOfPatches(t *testing.T) {
	patch := "*** Begin Patch\n*** Add File: research/q3/report.md\n+# Q3\n*** Update File: src/a.ts\n@@\n-x\n+y\n*** Move to: src/b.ts\n*** End Patch"
	want := []string{"research/q3/report.md", "src/a.ts", "src/b.ts"}
	wantList(t, WrittenPathsOf("apply_patch", m("input", patch)), want, "input")
	wantList(t, WrittenPathsOf("apply_patch", m("command", []any{"apply_patch", patch})), want, "argv")
	wantList(t, WrittenPathsOf("patch", m("patchText", patch)), want, "OpenCode")
	wantList(t, WrittenPathsOf("Bash", cmdIn("apply_patch <<'EOF'\n"+patch+"\nEOF")), want, "shell running apply_patch")
}

func TestWrittenPathsOfReadsWriteNothing(t *testing.T) {
	wantList(t, WrittenPathsOf("Read", m("file_path", "/r/a.md")), []string{}, "Read")
	wantList(t, WrittenPathsOf("read_file", m("path", "/r/a.md")), []string{}, "read_file")
	wantList(t, WrittenPathsOf("Bash", cmdIn("ls -la")), []string{}, "ls")
	wantList(t, WrittenPathsOf("mcp__github-token__create_issue", m("path", "x.md")), []string{}, "MCP")
	wantList(t, WrittenPathsOf("str_replace_editor", m("command", "view", "path", "/r/a.md")), []string{}, "view")
}

func TestParseMcpTool(t *testing.T) {
	s, n, ok := ParseMcpTool("mcp__git__git_status")
	if !ok || s != "git" || n != "git_status" {
		t.Errorf("ParseMcpTool = %q %q %v", s, n, ok)
	}
	if _, _, ok := ParseMcpTool("Bash"); ok {
		t.Error("Bash is not an MCP tool")
	}
}

// ─── hooks-written-files ────────────────────────────────────────────────────

func TestHookWrittenFilesEveryCLI(t *testing.T) {
	cwd := "/home/u/work"
	wantList(t, CallWrittenFiles("apply_patch", m("command", []any{"apply_patch", "*** Begin Patch\n*** Add File: research/r.md\n+x\n*** End Patch"}), cwd),
		[]string{cwd + "/research/r.md"}, "Codex apply_patch")
	wantList(t, CallWrittenFiles("apply_patch", m("input", "*** Begin Patch\n*** Update File: notes.md\n@@\n-a\n+b\n*** End Patch"), cwd),
		[]string{cwd + "/notes.md"}, "Codex PostToolUse")
	wantList(t, CallWrittenFiles("write_to_file", m("TargetFile", "/abs/research/plan.md", "CodeContent", "# plan"), cwd), []string{"/abs/research/plan.md"}, "Antigravity")
	wantList(t, CallWrittenFiles("write", m("filePath", "/abs/research/o.md", "content", "x"), cwd), []string{"/abs/research/o.md"}, "OpenCode")
	wantList(t, CallWrittenFiles("edit", m("path", "research/p.md", "oldText", "a", "newText", "b"), cwd), []string{cwd + "/research/p.md"}, "Pi relative")
	wantList(t, CallWrittenFiles("read", m("path", "x.md"), cwd), []string{}, "reads carry none")
	wantList(t, CallWrittenFiles("write", m("path", "/abs/y.md", "content", "z"), cwd), []string{"/abs/y.md"}, "pi write")
	wantList(t, CallWrittenFiles("Bash", cmdIn(`echo "- Jim: final pass" >> /home/u/offices/x/hive/research/hist/notes.md`), "/home/u/offices/x"),
		[]string{"/home/u/offices/x/hive/research/hist/notes.md"}, "Claude Bash append")
	var got []string
	got = append(got, CallWrittenFiles("Bash", cmdIn("cd hive && cat > research/a.md <<'EOF'\n# A\nEOF"), "/home/u/offices/x")...)
	got = append(got, CallWrittenFiles("apply_patch", m("command", []any{"apply_patch", "*** Begin Patch\n*** Update File: hive/research/b.md\n@@\n-a\n+b\n*** End Patch"}), "/home/u/offices/x")...)
	wantList(t, got, []string{"/home/u/offices/x/hive/research/a.md", "/home/u/offices/x/hive/research/b.md"}, "WSL relative writes stay Linux paths")
	wantList(t, CallWrittenFiles("Bash", cmdIn("od -c research/a.md | tail -5 2>/dev/null; mkdir -p research/new; ls > /dev/null 2>&1"), cwd), []string{}, "writes nothing")
}
