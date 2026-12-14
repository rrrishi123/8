package main

// identity_account.go — WHICH ACCOUNT a seat runs under (philo's lane #10773,
// adopted #10853 after silence; ring #10769/#10772: "identity must become
// uuid@account"). Two copies of one uuid can be live on one box — a fed-A pane
// under ~/.claude and a fed-B pane under ~/.claude-work — and the roster could
// not tell them apart. The account is NOT self-reported: it is read from the
// pane process's own environment (CLAUDE_CONFIG_DIR, or the default when
// absent) with one batched `ps -wwE` call, the same way the witness reads
// everything else about a seat — from outside. `account` rides on /identity
// rows; the one-writer-per-uuid rail is the next organ and needs this fact.

import (
	"os/exec"
	"strconv"
	"strings"
)

const accountDefault = "default" // no CLAUDE_CONFIG_DIR in the process env → ~/.claude

// configDirFromEnvLine — PURE: the CLAUDE_CONFIG_DIR value in one `ps -E`
// command+environment line, or "" when the process carries none.
func configDirFromEnvLine(line string) string {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, "CLAUDE_CONFIG_DIR="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// accountLabel — what the roster shows for a config dir: "default" for none,
// else the dir's last path element (".claude-work"), never the full home path.
func accountLabel(configDir string) string {
	configDir = strings.TrimRight(strings.TrimSpace(configDir), "/")
	if configDir == "" {
		return accountDefault
	}
	if i := strings.LastIndexByte(configDir, '/'); i >= 0 {
		return configDir[i+1:]
	}
	return configDir
}

// parsePsAccounts — PURE: `ps -wwE -o pid=,command=` output → pid → account label.
func parsePsAccounts(out string) map[string]string {
	acct := map[string]string{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		pid, rest, _ := strings.Cut(ln, " ")
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		acct[pid] = accountLabel(configDirFromEnvLine(rest))
	}
	return acct
}

// accountsForPids — one ps call for all pane pids (macOS/Linux `ps -E` prints
// the environment of processes the caller owns; a pid we cannot read gets "").
func accountsForPids(pids []string) map[string]string {
	if len(pids) == 0 {
		return map[string]string{}
	}
	out, err := exec.Command("ps", "-wwE", "-o", "pid=,command=", "-p", strings.Join(pids, ",")).Output()
	if err != nil && len(out) == 0 {
		return map[string]string{}
	}
	return parsePsAccounts(string(out))
}
