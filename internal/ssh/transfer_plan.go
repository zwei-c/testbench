package ssh

import (
	"fmt"
	"net"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"testbench/internal/store"
)

// TransferMode controls how RemoteTransferManager chooses a transfer route.
type TransferMode string

const (
	TransferModeAuto   TransferMode = "auto"
	TransferModeDirect TransferMode = "direct"
	TransferModeRelay  TransferMode = "relay"
	TransferModeStream TransferMode = "stream"
)

// TransferConflict controls how existing files at the destination are handled.
type TransferConflict string

const (
	TransferConflictOverwrite TransferConflict = "overwrite"
	TransferConflictSkip      TransferConflict = "skip"
	TransferConflictSync      TransferConflict = "sync"
)

// TransferRouteKind identifies the network topology used for a remote transfer.
type TransferRouteKind string

const (
	TransferRouteSameHost  TransferRouteKind = "same-host"
	TransferRouteDirect    TransferRouteKind = "direct"
	TransferRouteJumpPull  TransferRouteKind = "jump-pull"
	TransferRouteJumpRelay TransferRouteKind = "jump-relay"
	TransferRouteStream    TransferRouteKind = "stream"
)

// TransferEngine identifies the underlying transfer engine used to move bytes.
type TransferEngine string

const (
	TransferEngineRsync      TransferEngine = "rsync"
	TransferEngineTar        TransferEngine = "tar"
	TransferEngineSFTPStream TransferEngine = "sftp-stream"
)

// TransferItem describes a single file or directory selected on the source host.
type TransferItem struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size,omitempty"`
}

// TransferRequest specifies a remote-to-remote SFTP transfer job.
type TransferRequest struct {
	SourceHostID string           `json:"source_host_id"`
	DestHostID   string           `json:"dest_host_id"`
	Items        []TransferItem   `json:"items"`
	DestDir      string           `json:"dest_dir"`
	Mode         TransferMode     `json:"mode,omitempty"`
	RelayHostID  string           `json:"relay_host_id,omitempty"`
	Conflict     TransferConflict `json:"conflict,omitempty"`
	Compress     bool             `json:"compress,omitempty"`
}

// TransferRouteStep describes one candidate execution strategy in priority order.
type TransferRouteStep struct {
	Kind           TransferRouteKind `json:"kind"`
	Label          string            `json:"label"`
	Description    string            `json:"description"`
	PivotHostID    string            `json:"pivot_host_id,omitempty"`
	PivotHostName  string            `json:"pivot_host_name,omitempty"`
	SourceHops     []store.SSHHost   `json:"-"` // hops from pivot to source (empty when pivot == source)
	DestHops       []store.SSHHost   `json:"-"` // hops from pivot to dest (empty when pivot == dest)
	UsesLocalMedia bool              `json:"uses_local_bandwidth"`
}

// TransferPlan summarizes the analyzed jump-host topology and ordered candidate routes.
type TransferPlan struct {
	SourceHostID   string              `json:"source_host_id"`
	SourceHostName string              `json:"source_host_name"`
	DestHostID     string              `json:"dest_host_id"`
	DestHostName   string              `json:"dest_host_name"`
	Mode           TransferMode        `json:"mode"`
	RelayHostID    string              `json:"relay_host_id,omitempty"`
	RelayHostName  string              `json:"relay_host_name,omitempty"`
	CommonJumpID   string              `json:"common_jump_id,omitempty"`
	CommonJumpName string              `json:"common_jump_name,omitempty"`
	SourceChain    []string            `json:"source_chain"`
	DestChain      []string            `json:"dest_chain"`
	Recommended    TransferRouteStep   `json:"recommended"`
	Candidates     []TransferRouteStep `json:"candidates"`
}

// NormalizeTransferMode returns a canonical TransferMode, defaulting to TransferModeAuto.
func NormalizeTransferMode(mode TransferMode) TransferMode {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case string(TransferModeDirect):
		return TransferModeDirect
	case string(TransferModeRelay):
		return TransferModeRelay
	case string(TransferModeStream):
		return TransferModeStream
	default:
		return TransferModeAuto
	}
}

// NormalizeTransferConflict returns a canonical TransferConflict, defaulting to overwrite.
func NormalizeTransferConflict(conflict TransferConflict) TransferConflict {
	switch strings.ToLower(strings.TrimSpace(string(conflict))) {
	case string(TransferConflictSkip):
		return TransferConflictSkip
	case string(TransferConflictSync):
		return TransferConflictSync
	default:
		return TransferConflictOverwrite
	}
}

// hostChainNames extracts display names for each host in a chain.
func hostChainNames(chain []store.SSHHost) []string {
	names := make([]string, len(chain))
	for i, h := range chain {
		names[i] = hostDisplayName(h)
	}
	return names
}

func hostDisplayName(h store.SSHHost) string {
	if strings.TrimSpace(h.Name) != "" {
		return h.Name
	}
	if strings.TrimSpace(h.Address) != "" {
		return h.Address
	}
	return h.ID
}

// validateTransferIdentity rejects usernames/addresses that OpenSSH could parse as
// command-line options or that contain whitespace/control characters. Transfer
// commands are assembled for remote shell execution, so these values must stay
// strict even though shell quoting is applied.
func validateTransferIdentity(field, value string) error {
	if value == "" {
		return nil
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("%w: %s 不得包含空白或控制字元", store.ErrInvalid, field)
		}
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("%w: %s 不得以 '-' 開頭", store.ErrInvalid, field)
	}
	return nil
}

func validateTransferHopIdentity(role string, h store.SSHHost) error {
	if err := validateTransferIdentity(role+" username", h.Username); err != nil {
		return err
	}
	return validateTransferIdentity(role+" address", h.Address)
}

// findHostInChain returns the index of hostID in chain, or -1 if absent.
func findHostInChain(chain []store.SSHHost, hostID string) int {
	for i, h := range chain {
		if h.ID == hostID {
			return i
		}
	}
	return -1
}

// findDeepestCommonJump finds the deepest shared jump host (LCA) across chainA and chainB.
// It inspects the common prefix first, then falls back to the deepest host shared by both jump lists.
func findDeepestCommonJump(chainA, chainB []store.SSHHost) (idxA int, idxB int, found bool) {
	if len(chainA) == 0 || len(chainB) == 0 {
		return -1, -1, false
	}
	// Walk deepest-first along chainA's jumps (excluding target A unless matched separately).
	for i := len(chainA) - 2; i >= 0; i-- {
		for j := len(chainB) - 2; j >= 0; j-- {
			if chainA[i].ID == chainB[j].ID {
				return i, j, true
			}
		}
	}
	return -1, -1, false
}

// resolveTransferHop resolves effective SSH port/user/credential for xRDP/VNC/SSH hosts.
func resolveTransferHop(h store.SSHHost) store.SSHHost {
	resolved := resolveSFTPHop(h)
	resolved.Port = h.EffectiveSSHPort()
	return resolved
}

func resolveTransferHops(hops []store.SSHHost) []store.SSHHost {
	if len(hops) == 0 {
		return nil
	}
	out := make([]store.SSHHost, len(hops))
	for i, h := range hops {
		out[i] = resolveTransferHop(h)
	}
	return out
}

func joinHopArrow(names ...string) string {
	filtered := make([]string, 0, len(names))
	for _, n := range names {
		if strings.TrimSpace(n) != "" {
			filtered = append(filtered, n)
		}
	}
	return strings.Join(filtered, " → ")
}

// BuildTransferPlan computes the ordered list of execution route candidates from the
// source and destination jump chains plus optional manual relay host.
func BuildTransferPlan(
	chainA []store.SSHHost,
	chainB []store.SSHHost,
	relayHost *store.SSHHost,
	mode TransferMode,
) (TransferPlan, error) {
	if len(chainA) == 0 || len(chainB) == 0 {
		return TransferPlan{}, fmt.Errorf("%w: source and destination host chains must not be empty", store.ErrInvalid)
	}
	for i, h := range chainA {
		if err := validateTransferHopIdentity(fmt.Sprintf("source hop %d", i+1), h); err != nil {
			return TransferPlan{}, err
		}
	}
	for i, h := range chainB {
		if err := validateTransferHopIdentity(fmt.Sprintf("destination hop %d", i+1), h); err != nil {
			return TransferPlan{}, err
		}
	}
	if relayHost != nil {
		if err := validateTransferHopIdentity("relay host", *relayHost); err != nil {
			return TransferPlan{}, err
		}
	}

	mode = NormalizeTransferMode(mode)
	src := resolveTransferHop(chainA[len(chainA)-1])
	dst := resolveTransferHop(chainB[len(chainB)-1])
	srcName := hostDisplayName(src)
	dstName := hostDisplayName(dst)

	plan := TransferPlan{
		SourceHostID:   src.ID,
		SourceHostName: srcName,
		DestHostID:     dst.ID,
		DestHostName:   dstName,
		Mode:           mode,
		SourceChain:    hostChainNames(chainA),
		DestChain:      hostChainNames(chainB),
	}

	lcaIdxA, lcaIdxB, hasLCA := findDeepestCommonJump(chainA, chainB)
	if hasLCA {
		plan.CommonJumpID = chainA[lcaIdxA].ID
		plan.CommonJumpName = hostDisplayName(chainA[lcaIdxA])
	}

	streamStep := TransferRouteStep{
		Kind:           TransferRouteStream,
		Label:          fmt.Sprintf("%s → 本機記憶體 → %s", srcName, dstName),
		Description:    "由 Testbench 後端在記憶體內並發串流（不落本地磁碟，適用跨網段或純 SFTP）",
		UsesLocalMedia: true,
	}

	// Case 0: Same host copy.
	if src.ID == dst.ID {
		sameStep := TransferRouteStep{
			Kind:          TransferRouteSameHost,
			Label:         fmt.Sprintf("%s 本機複製", srcName),
			Description:   "同一主機內部直接複製，不經網路傳輸",
			PivotHostID:   src.ID,
			PivotHostName: srcName,
		}
		switch mode {
		case TransferModeStream:
			plan.Candidates = []TransferRouteStep{streamStep}
		case TransferModeAuto:
			plan.Candidates = []TransferRouteStep{sameStep, streamStep}
		default:
			plan.Candidates = []TransferRouteStep{sameStep}
		}
		plan.Recommended = plan.Candidates[0]
		return plan, nil
	}

	// Explicit stream-only mode.
	if mode == TransferModeStream {
		plan.Candidates = []TransferRouteStep{streamStep}
		plan.Recommended = streamStep
		return plan, nil
	}

	// Helper to build a relay step via pivot host M.
	makeRelayStep := func(pivot store.SSHHost) TransferRouteStep {
		pName := hostDisplayName(pivot)
		var srcHops []store.SSHHost
		if pivot.ID != src.ID {
			if idx := findHostInChain(chainA, pivot.ID); idx >= 0 && idx < len(chainA)-1 {
				srcHops = resolveTransferHops(chainA[idx+1:])
			} else {
				srcHops = []store.SSHHost{src}
			}
		}
		var dstHops []store.SSHHost
		if pivot.ID != dst.ID {
			if idx := findHostInChain(chainB, pivot.ID); idx >= 0 && idx < len(chainB)-1 {
				dstHops = resolveTransferHops(chainB[idx+1:])
			} else {
				dstHops = []store.SSHHost{dst}
			}
		}

		// If pivot == dst, it is a jump-pull.
		if pivot.ID == dst.ID {
			hopNames := append([]string{dstName}, hostChainNames(srcHops)...)
			return TransferRouteStep{
				Kind:          TransferRouteJumpPull,
				Label:         strings.Join(hopNames, " ← "),
				Description:   fmt.Sprintf("由 %s 主動拉取（避免內網機反連跳板機失敗），流量不經本機", dstName),
				PivotHostID:   dst.ID,
				PivotHostName: dstName,
				SourceHops:    srcHops,
			}
		}
		// If pivot == src, it is a direct push (possibly with -J hops to dst).
		if pivot.ID == src.ID {
			kind := TransferRouteDirect
			desc := fmt.Sprintf("由 %s 直接推送至 %s，流量全走內網", srcName, dstName)
			if len(dstHops) > 1 {
				kind = TransferRouteJumpRelay
				desc = fmt.Sprintf("由 %s 經跳板鏈推送至 %s，流量不經本機", srcName, dstName)
			}
			hopNames := append([]string{srcName}, hostChainNames(dstHops)...)
			return TransferRouteStep{
				Kind:          kind,
				Label:         joinHopArrow(hopNames...),
				Description:   desc,
				PivotHostID:   src.ID,
				PivotHostName: srcName,
				DestHops:      dstHops,
			}
		}

		// True third-party relay pivot M: A -> ... -> M -> ... -> B.
		leftNames := []string{srcName}
		if len(srcHops) > 1 {
			for i := len(srcHops) - 2; i >= 0; i-- {
				leftNames = append(leftNames, hostDisplayName(srcHops[i]))
			}
		}
		leftNames = append(leftNames, pName)
		rightNames := hostChainNames(dstHops)
		allNames := append(leftNames, rightNames...)

		return TransferRouteStep{
			Kind:          TransferRouteJumpRelay,
			Label:         joinHopArrow(allNames...),
			Description:   fmt.Sprintf("透過中繼機 %s 串流轉傳，流量留在實驗室內網", pName),
			PivotHostID:   pivot.ID,
			PivotHostName: pName,
			SourceHops:    srcHops,
			DestHops:      dstHops,
		}
	}

	// Explicit manual relay host selected (ignored when caller explicitly requested direct mode).
	if mode != TransferModeDirect && relayHost != nil && strings.TrimSpace(relayHost.ID) != "" {
		resolvedRelay := resolveTransferHop(*relayHost)
		plan.RelayHostID = resolvedRelay.ID
		plan.RelayHostName = hostDisplayName(resolvedRelay)
		relayStep := makeRelayStep(resolvedRelay)
		if mode == TransferModeRelay {
			plan.Candidates = []TransferRouteStep{relayStep}
		} else {
			plan.Candidates = []TransferRouteStep{relayStep, streamStep}
		}
		plan.Recommended = plan.Candidates[0]
		return plan, nil
	}

	// Mode == relay without explicit relayHost: require LCA jump host.
	if mode == TransferModeRelay {
		if hasLCA {
			lcaHost := chainA[lcaIdxA]
			plan.RelayHostID = lcaHost.ID
			plan.RelayHostName = hostDisplayName(lcaHost)
			relayStep := makeRelayStep(lcaHost)
			plan.Candidates = []TransferRouteStep{relayStep}
			plan.Recommended = relayStep
			return plan, nil
		}
		return TransferPlan{}, fmt.Errorf("%w: 未指定中繼主機，且來源與目標沒有共同跳板機", store.ErrInvalid)
	}

	candidates := make([]TransferRouteStep, 0, 4)

	// Case 1: Destination B is a jump host of Source A (chainA = [..., B, ..., A]).
	// Always pull from B to avoid NAT / firewall / external-IP reverse-connect failures!
	if idxBInA := findHostInChain(chainA, dst.ID); idxBInA >= 0 && idxBInA < len(chainA)-1 {
		pullStep := makeRelayStep(dst)
		candidates = append(candidates, pullStep)
		if mode == TransferModeAuto {
			candidates = append(candidates, streamStep)
		}
		plan.Candidates = candidates
		plan.Recommended = candidates[0]
		return plan, nil
	}

	// Case 2: Source A is a jump host of Destination B (chainB = [..., A, ..., B]).
	// Push directly from A along B's remaining hops (guaranteed reachable by topology).
	if idxAInB := findHostInChain(chainB, src.ID); idxAInB >= 0 && idxAInB < len(chainB)-1 {
		pushStep := makeRelayStep(src)
		candidates = append(candidates, pushStep)
		if mode == TransferModeAuto {
			candidates = append(candidates, streamStep)
		}
		plan.Candidates = candidates
		plan.Recommended = candidates[0]
		return plan, nil
	}

	// Case 3: Common jump host LCA exists.
	if hasLCA {
		lcaHost := chainA[lcaIdxA]
		suffixALen := len(chainA) - 1 - lcaIdxA
		suffixBLen := len(chainB) - 1 - lcaIdxB

		directStep := TransferRouteStep{
			Kind:          TransferRouteDirect,
			Label:         fmt.Sprintf("%s → %s", srcName, dstName),
			Description:   fmt.Sprintf("同跳板機 %s 底下內網直傳，速度最快且不經本機", hostDisplayName(lcaHost)),
			PivotHostID:   src.ID,
			PivotHostName: srcName,
			DestHops:      []store.SSHHost{dst},
		}
		lcaRelayStep := makeRelayStep(lcaHost)

		if suffixALen == 1 && suffixBLen == 1 {
			// Siblings directly behind the same jump host:
			// Try A -> B direct first; if VLANs are isolated, fall back to A -> J -> B on LCA.
			candidates = append(candidates, directStep)
			if mode == TransferModeAuto {
				candidates = append(candidates, lcaRelayStep, streamStep)
			}
		} else {
			// Multi-hop behind LCA (e.g. [J1, J2, A] -> [J1, J3, B]):
			// Pivot at LCA J1 first so traffic stays inside J1's network.
			if mode == TransferModeDirect {
				candidates = append(candidates, directStep)
			} else {
				candidates = append(candidates, lcaRelayStep, directStep, streamStep)
			}
		}
		plan.Candidates = candidates
		plan.Recommended = candidates[0]
		return plan, nil
	}

	// Case 4: Disjoint chains (no common jump host).
	// Subcase 4a: Both A and B have no jump hosts (typical flat lab LAN).
	if len(chainA) == 1 && len(chainB) == 1 {
		directPush := TransferRouteStep{
			Kind:          TransferRouteDirect,
			Label:         fmt.Sprintf("%s → %s", srcName, dstName),
			Description:   "實驗室內網直傳，流量完全不經本機",
			PivotHostID:   src.ID,
			PivotHostName: srcName,
			DestHops:      []store.SSHHost{dst},
		}
		directPull := TransferRouteStep{
			Kind:          TransferRouteJumpPull,
			Label:         fmt.Sprintf("%s ← %s", dstName, srcName),
			Description:   fmt.Sprintf("反向由 %s 主動拉取（適用單向防火牆）", dstName),
			PivotHostID:   dst.ID,
			PivotHostName: dstName,
			SourceHops:    []store.SSHHost{src},
		}
		candidates = append(candidates, directPush)
		if mode == TransferModeAuto {
			candidates = append(candidates, directPull, streamStep)
		}
		plan.Candidates = candidates
		plan.Recommended = candidates[0]
		return plan, nil
	}

	// Subcase 4b: One or both have separate jump chains.
	// If A is direct and B has jump J_b, J_b may be able to pull from A and push to B;
	// or A may reach B's jump chain via -J. Always keep in-memory stream as reliable fallback.
	if mode == TransferModeDirect {
		candidates = append(candidates, TransferRouteStep{
			Kind:          TransferRouteDirect,
			Label:         fmt.Sprintf("%s → %s", srcName, dstName),
			Description:   "強制嘗試由來源主機直接推送至目標主機",
			PivotHostID:   src.ID,
			PivotHostName: srcName,
			DestHops:      resolveTransferHops(chainB),
		})
	} else {
		if len(chainA) == 1 && len(chainB) > 1 {
			// B's outermost jump might reach A directly.
			jb := chainB[0]
			candidates = append(candidates, makeRelayStep(jb))
		} else if len(chainB) == 1 && len(chainA) > 1 {
			// A's outermost jump might reach B directly.
			ja := chainA[0]
			candidates = append(candidates, makeRelayStep(ja))
		}
		// Direct attempt with B's chain if reachable, then guaranteed stream fallback.
		candidates = append(candidates, streamStep)
	}

	plan.Candidates = candidates
	plan.Recommended = candidates[0]
	return plan, nil
}

// posixQuote safely single-quotes an arbitrary string for POSIX sh execution.
func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// formatSSHJumpSpec formats a single hop for OpenSSH `-J user@host:port`.
func formatSSHJumpSpec(h store.SSHHost) string {
	host := strings.TrimSpace(h.Address)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	port := h.EffectiveSSHPort()
	user := strings.TrimSpace(h.Username)
	if user != "" {
		return fmt.Sprintf("%s@%s:%d", user, host, port)
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// formatSSHTarget formats `user@host` for an OpenSSH target argument.
func formatSSHTarget(h store.SSHHost) string {
	host := strings.TrimSpace(h.Address)
	user := strings.TrimSpace(h.Username)
	if user != "" {
		return user + "@" + host
	}
	return host
}

// formatRsyncRemoteHost formats `user@host` (bracketing IPv6) for rsync remote specs.
func formatRsyncRemoteHost(h store.SSHHost) string {
	host := strings.TrimSpace(h.Address)
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		host = "[" + host + "]"
	}
	user := strings.TrimSpace(h.Username)
	if user != "" {
		return user + "@" + host
	}
	return host
}

// buildSSHTransportArgs constructs OpenSSH CLI flags for reaching hops[len(hops)-1]
// through hops[0..len(hops)-2] as ProxyJump (-J) hosts.
func buildSSHTransportArgs(hops []store.SSHHost) []string {
	if len(hops) == 0 {
		return nil
	}
	target := hops[len(hops)-1]
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "LogLevel=ERROR",
		"-p", strconv.Itoa(target.EffectiveSSHPort()),
	}
	if len(hops) > 1 {
		jumps := make([]string, 0, len(hops)-1)
		for _, j := range hops[:len(hops)-1] {
			jumps = append(jumps, formatSSHJumpSpec(j))
		}
		args = append(args, "-J", strings.Join(jumps, ","))
	}
	return args
}

// buildSSHCommandString renders `ssh <args...>` suitable for `-e` or shell execution.
// It intentionally omits `--` because rsync appends `-l user host` after the -e command.
func buildSSHCommandString(hops []store.SSHHost) string {
	args := buildSSHTransportArgs(hops)
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, "ssh")
	for _, a := range args {
		parts = append(parts, posixQuote(a))
	}
	return strings.Join(parts, " ")
}

// buildSSHExecCommand renders a direct `ssh <args> -- target command` invocation.
// The `--` terminates OpenSSH option parsing so a target can never be mistaken
// for an option even if validation is bypassed.
func buildSSHExecCommand(hops []store.SSHHost, remoteCmd string) string {
	if len(hops) == 0 {
		return ""
	}
	target := hops[len(hops)-1]
	return fmt.Sprintf(
		"%s -- %s %s",
		buildSSHCommandString(hops),
		posixQuote(formatSSHTarget(target)),
		posixQuote(remoteCmd),
	)
}

// groupTransferItemsByParent cleans all source paths and computes the deepest common
// parent directory plus each item's relative path under that parent.
func groupTransferItemsByParent(items []TransferItem) (baseDir string, relNames []string, err error) {
	if len(items) == 0 {
		return "", nil, fmt.Errorf("%w: at least one transfer item is required", store.ErrInvalid)
	}
	cleaned := make([]string, 0, len(items))
	for _, it := range items {
		p, cleanErr := CleanRemotePath(it.Path)
		if cleanErr != nil {
			return "", nil, cleanErr
		}
		if p == "/" {
			return "", nil, fmt.Errorf("%w: cannot transfer root directory /", store.ErrInvalid)
		}
		cleaned = append(cleaned, p)
	}

	// Start with parent directory of the first item.
	base := path.Dir(cleaned[0])
	for _, p := range cleaned[1:] {
		dir := path.Dir(p)
		for base != "/" && dir != base && !strings.HasPrefix(dir, base+"/") {
			base = path.Dir(base)
		}
	}

	relNames = make([]string, 0, len(cleaned))
	seen := make(map[string]struct{}, len(cleaned))
	for _, p := range cleaned {
		rel := strings.TrimPrefix(p, base)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || rel == "." {
			return "", nil, fmt.Errorf("%w: invalid relative transfer path for %s", store.ErrInvalid, p)
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		relNames = append(relNames, rel)
	}
	return base, relNames, nil
}

// buildRsyncCommand constructs an rsync command using `--from0 --files-from=-` so filenames
// with spaces, quotes, or unicode transfer safely without double-escaping bugs.
// direction: "same" | "push" | "pull".
func buildRsyncCommand(
	direction string,
	remoteHops []store.SSHHost,
	srcBaseDir string,
	destDir string,
	conflict TransferConflict,
	compress bool,
) string {
	flags := []string{"-a", "-r", "--partial", "--info=progress2", "--from0", "--files-from=-"}
	if compress {
		flags = append(flags, "-z")
	}
	switch NormalizeTransferConflict(conflict) {
	case TransferConflictSkip:
		flags = append(flags, "--ignore-existing")
	case TransferConflictSync:
		flags = append(flags, "--update")
	}

	srcRoot := strings.TrimRight(srcBaseDir, "/") + "/"
	if srcBaseDir == "/" {
		srcRoot = "/"
	}
	dstRoot := strings.TrimRight(destDir, "/") + "/"
	if destDir == "/" {
		dstRoot = "/"
	}

	var b strings.Builder
	b.WriteString("rsync ")
	b.WriteString(strings.Join(flags, " "))

	switch direction {
	case "same":
		b.WriteString(" -- ")
		b.WriteString(posixQuote(srcRoot))
		b.WriteString(" ")
		b.WriteString(posixQuote(dstRoot))
	case "push":
		target := remoteHops[len(remoteHops)-1]
		b.WriteString(" -s -e ")
		b.WriteString(posixQuote(buildSSHCommandString(remoteHops)))
		b.WriteString(" -- ")
		b.WriteString(posixQuote(srcRoot))
		b.WriteString(" ")
		b.WriteString(posixQuote(formatRsyncRemoteHost(target) + ":" + dstRoot))
	case "pull":
		target := remoteHops[len(remoteHops)-1]
		b.WriteString(" -s -e ")
		b.WriteString(posixQuote(buildSSHCommandString(remoteHops)))
		b.WriteString(" -- ")
		b.WriteString(posixQuote(formatRsyncRemoteHost(target) + ":" + srcRoot))
		b.WriteString(" ")
		b.WriteString(posixQuote(dstRoot))
	}
	return b.String()
}

// buildTarPipeCommand builds a POSIX sh pipeline for tar-based direct push, jump-pull,
// or jump-relay transfers (with optional gzip compression and conflict flags).
func buildTarPipeCommand(
	step TransferRouteStep,
	srcBaseDir string,
	relNames []string,
	destDir string,
	conflict TransferConflict,
	compress bool,
) string {
	var tarItems strings.Builder
	for i, name := range relNames {
		if i > 0 {
			tarItems.WriteByte(' ')
		}
		tarItems.WriteString(posixQuote(name))
	}

	createFlag := "-cf -"
	extractFlag := "-xvf -"
	if compress {
		createFlag = "-czf -"
		extractFlag = "-xzvf -"
	}
	extraExtract := ""
	switch NormalizeTransferConflict(conflict) {
	case TransferConflictSkip:
		extraExtract = " --skip-old-files"
	case TransferConflictSync:
		extraExtract = " --keep-newer-files"
	}

	srcCmd := fmt.Sprintf("tar %s -C %s -- %s", createFlag, posixQuote(srcBaseDir), tarItems.String())
	dstCmd := fmt.Sprintf("mkdir -p %s && tar %s%s -C %s", posixQuote(destDir), extractFlag, extraExtract, posixQuote(destDir))

	switch step.Kind {
	case TransferRouteSameHost:
		return fmt.Sprintf("set -o pipefail 2>/dev/null || true; %s | (%s)", srcCmd, dstCmd)
	case TransferRouteDirect:
		sshDst := buildSSHExecCommand(step.DestHops, dstCmd)
		return fmt.Sprintf("set -o pipefail 2>/dev/null || true; %s | %s", srcCmd, sshDst)
	case TransferRouteJumpPull:
		sshSrc := buildSSHExecCommand(step.SourceHops, srcCmd)
		return fmt.Sprintf("set -o pipefail 2>/dev/null || true; %s | (%s)", sshSrc, dstCmd)
	default:
		// Jump relay: pivot runs ssh A "tar -cf ..." | ssh B "tar -xf ..."
		// Also handle case where pivot == src (multi-hop push) or pivot == dst.
		left := srcCmd
		if len(step.SourceHops) > 0 {
			left = buildSSHExecCommand(step.SourceHops, srcCmd)
		}
		right := "(" + dstCmd + ")"
		if len(step.DestHops) > 0 {
			right = buildSSHExecCommand(step.DestHops, dstCmd)
		}
		return fmt.Sprintf("set -o pipefail 2>/dev/null || true; %s | %s", left, right)
	}
}

// RsyncProgress holds parsed values from a single `rsync --info=progress2` update.
type RsyncProgress struct {
	TransferredBytes int64
	Percent          int
	SpeedBPS         float64
	FilesDone        int
	FilesTotal       int
	HasFileCounts    bool
}

var (
	rsyncProgressRe = regexp.MustCompile(`^\s*([\d,]+)\s+(\d+)%\s+([\d.]+)([A-Za-z]+/s)\s+\S+(?:\s+\(xfr#(\d+),\s*(?:to-chk|ir-chk)=(\d+)/(\d+)\))?`)
)

// parseRsyncProgress2Line parses one line from `rsync --info=progress2`.
func parseRsyncProgress2Line(line string) (RsyncProgress, bool) {
	m := rsyncProgressRe.FindStringSubmatch(strings.TrimSpace(line))
	if len(m) < 5 {
		return RsyncProgress{}, false
	}
	bytesStr := strings.ReplaceAll(m[1], ",", "")
	transferred, err := strconv.ParseInt(bytesStr, 10, 64)
	if err != nil {
		return RsyncProgress{}, false
	}
	pct, err := strconv.Atoi(m[2])
	if err != nil {
		return RsyncProgress{}, false
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	speedVal, err := strconv.ParseFloat(m[3], 64)
	if err != nil {
		speedVal = 0
	}
	speedBPS := speedVal * speedUnitMultiplier(m[4])

	out := RsyncProgress{
		TransferredBytes: transferred,
		Percent:          pct,
		SpeedBPS:         speedBPS,
	}
	if len(m) >= 8 && m[6] != "" && m[7] != "" {
		rem, err1 := strconv.Atoi(m[6])
		total, err2 := strconv.Atoi(m[7])
		if err1 == nil && err2 == nil && total > 0 {
			done := total - rem
			if done < 0 {
				done = 0
			}
			out.FilesDone = done
			out.FilesTotal = total
			out.HasFileCounts = true
		}
	}
	return out, true
}

func speedUnitMultiplier(unit string) float64 {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "b/s":
		return 1
	case "kb/s":
		return 1024
	case "mb/s":
		return 1024 * 1024
	case "gb/s":
		return 1024 * 1024 * 1024
	case "tb/s":
		return 1024 * 1024 * 1024 * 1024
	default:
		return 1
	}
}
