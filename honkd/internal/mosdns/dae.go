package mosdns

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	mosdnsLinkMarker           = "# mosdns-backend: enabled"
	mosdnsRoutingBypassRule    = "pname(mosdns) && dport(53) -> direct(must)"
	mosdnsRoutingBypassComment = "# managed: mosdns-backend"
	mosdnsRoutingBypassLine    = mosdnsRoutingBypassRule + " " + mosdnsRoutingBypassComment
)

var (
	reUpstreamCall        = regexp.MustCompile(`\bupstream\s*\(([^)]*)\)`)
	reFallbackLine        = regexp.MustCompile(`^(\s*fallback\s*:\s*)(\S+)(.*)$`)
	reMosdnsRoutingBypass = regexp.MustCompile(`(?i)^pname\s*\(\s*mosdns\s*\)\s*&&\s*dport\s*\(\s*53\s*\)\s*->\s*direct\s*\(\s*must\s*\)$`)
)

// IsLinkedContent reports whether a 40-dns.dae file has been linked to mosdns.
func IsLinkedContent(content string) bool {
	if strings.Contains(content, mosdnsLinkMarker) {
		return true
	}
	return strings.Contains(content, "mosdns_cn:") && strings.Contains(content, "mosdns_remote:")
}

func isDomesticUpstream(name, addr string) bool {
	lname := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range []string{"ali", "cn", "dnspod", "local", "china"} {
		if strings.Contains(lname, kw) {
			return true
		}
	}
	laddr := strings.ToLower(strings.TrimSpace(addr))
	for _, ip := range []string{"223.5.5.5", "223.6.6.6", "119.29.29.29", "114.114.114.114", "180.76.76.76"} {
		if strings.Contains(laddr, ip) {
			return true
		}
	}
	return false
}

type parsedUpstream struct {
	name     string
	addr     string
	domestic bool
}

func parseUpstreamEntries(content string) []parsedUpstream {
	lines := splitLines(content)
	inUpstream := false
	depth := 0
	var out []parsedUpstream

	for _, rawLine := range lines {
		code := stripLineComment(rawLine)
		trimmed := strings.TrimSpace(code)

		if !inUpstream {
			if isBlockHeader(trimmed, "upstream") {
				inUpstream = true
				depth = countBraces(trimmed)
				if depth <= 0 {
					// Brace might be on the next line; wait for it.
					depth = 0
				}
			}
			continue
		}

		// Handle standalone opening brace if upstream was on previous line.
		if depth == 0 && strings.Contains(trimmed, "{") {
			depth += countBraces(trimmed)
			if depth <= 0 {
				inUpstream = false
			}
			continue
		}

		if trimmed != "" && !strings.HasPrefix(trimmed, "}") {
			if name, addr, ok := parseUpstreamLine(trimmed); ok {
				lname := strings.ToLower(name)
				if lname != "mosdns_cn" && lname != "mosdns_remote" {
					out = append(out, parsedUpstream{
						name:     name,
						addr:     addr,
						domestic: isDomesticUpstream(name, addr),
					})
				}
			}
		}

		depth += countBraces(trimmed)
		if depth <= 0 {
			inUpstream = false
			depth = 0
		}
	}

	return out
}

// ParseDAEUpstreams extracts domestic (CN) and remote upstream addresses from a 40-dns.dae file.
func ParseDAEUpstreams(content string) (cn []string, remote []string) {
	entries := parseUpstreamEntries(content)
	seenCN := make(map[string]struct{})
	seenRemote := make(map[string]struct{})

	for _, e := range entries {
		norm := NormalizeUpstream(e.addr)
		if norm == "" {
			continue
		}
		if e.domestic {
			if _, ok := seenCN[norm]; !ok {
				seenCN[norm] = struct{}{}
				cn = append(cn, norm)
			}
		} else {
			if _, ok := seenRemote[norm]; !ok {
				seenRemote[norm] = struct{}{}
				remote = append(remote, norm)
			}
		}
	}
	return cn, remote
}

// RewriteDAEForMosdns rewrites a 40-dns.dae file to route DNS queries through
// local mosdns CN and remote listeners while preserving match rules and rejects.
func RewriteDAEForMosdns(content string, cnPort, remotePort int) string {
	if cnPort <= 0 {
		cnPort = DefaultCNPort
	}
	if remotePort <= 0 {
		remotePort = DefaultRemotePort
	}

	if strings.TrimSpace(content) == "" {
		return renderDefaultLinkedDAE(cnPort, remotePort)
	}

	upstreamClass := make(map[string]bool)
	for _, e := range parseUpstreamEntries(content) {
		upstreamClass[strings.ToLower(e.name)] = e.domestic
	}

	mapTarget := func(target string) string {
		t := strings.TrimSpace(target)
		lt := strings.ToLower(t)
		switch lt {
		case "mosdns_cn":
			return "mosdns_cn"
		case "mosdns_remote":
			return "mosdns_remote"
		case "reject", "asis", "accept":
			return t
		}
		if domestic, ok := upstreamClass[lt]; ok {
			if domestic {
				return "mosdns_cn"
			}
			return "mosdns_remote"
		}
		if isDomesticUpstream(t, "") {
			return "mosdns_cn"
		}
		return "mosdns_remote"
	}

	lines := splitLines(content)
	var out []string

	hasMarker := false
	for _, l := range lines {
		if strings.TrimSpace(l) == mosdnsLinkMarker {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		out = append(out, mosdnsLinkMarker)
	}

	type sectionKind int
	const (
		secNone sectionKind = iota
		secUpstream
		secRequest
		secResponse
	)

	curSec := secNone
	secDepth := 0
	awaitOpenBrace := false
	upstreamReplaced := false

	for _, rawLine := range lines {
		code, comment := splitCodeAndComment(rawLine)
		trimmed := strings.TrimSpace(code)

		switch curSec {
		case secNone:
			switch {
			case isBlockHeader(trimmed, "upstream"):
				indent := leadingWhitespace(rawLine)
				out = append(out,
					fmt.Sprintf("%supstream {", indent),
					fmt.Sprintf("%s    mosdns_cn: 'udp://127.0.0.1:%d' -> direct", indent, cnPort),
					fmt.Sprintf("%s    mosdns_remote: 'udp://127.0.0.1:%d' -> direct", indent, remotePort),
					fmt.Sprintf("%s}", indent),
				)
				upstreamReplaced = true
				secDepth = countBraces(trimmed)
				if secDepth > 0 {
					curSec = secUpstream
				} else if !strings.Contains(trimmed, "{") {
					curSec = secUpstream
					awaitOpenBrace = true
				}
				continue

			case isBlockHeader(trimmed, "request"):
				out = append(out, rawLine)
				secDepth = countBraces(trimmed)
				if secDepth > 0 {
					curSec = secRequest
				} else if !strings.Contains(trimmed, "{") {
					curSec = secRequest
					awaitOpenBrace = true
				}
				continue

			case isBlockHeader(trimmed, "response"):
				out = append(out, rawLine)
				secDepth = countBraces(trimmed)
				if secDepth > 0 {
					curSec = secResponse
				} else if !strings.Contains(trimmed, "{") {
					curSec = secResponse
					awaitOpenBrace = true
				}
				continue

			default:
				out = append(out, rawLine)
			}

		case secUpstream:
			if awaitOpenBrace {
				if strings.Contains(trimmed, "{") {
					awaitOpenBrace = false
					secDepth = countBraces(trimmed)
					if secDepth <= 0 {
						curSec = secNone
						secDepth = 0
					}
				}
				continue
			}
			secDepth += countBraces(trimmed)
			if secDepth <= 0 {
				curSec = secNone
				secDepth = 0
			}

		case secRequest:
			if awaitOpenBrace {
				out = append(out, rawLine)
				if strings.Contains(trimmed, "{") {
					awaitOpenBrace = false
					secDepth = countBraces(trimmed)
					if secDepth <= 0 {
						curSec = secNone
						secDepth = 0
					}
				}
				continue
			}
			nextDepth := secDepth + countBraces(trimmed)
			if trimmed == "" || trimmed == "}" || trimmed == "{" {
				out = append(out, rawLine)
			} else {
				out = append(out, rewriteRequestLine(code, comment, mapTarget))
			}
			secDepth = nextDepth
			if secDepth <= 0 {
				curSec = secNone
				secDepth = 0
			}

		case secResponse:
			if awaitOpenBrace {
				out = append(out, rawLine)
				if strings.Contains(trimmed, "{") {
					awaitOpenBrace = false
					secDepth = countBraces(trimmed)
					if secDepth <= 0 {
						curSec = secNone
						secDepth = 0
					}
				}
				continue
			}
			nextDepth := secDepth + countBraces(trimmed)
			if trimmed == "" || trimmed == "}" || trimmed == "{" {
				out = append(out, rawLine)
			} else {
				out = append(out, rewriteResponseLine(code, comment, mapTarget))
			}
			secDepth = nextDepth
			if secDepth <= 0 {
				curSec = secNone
				secDepth = 0
			}
		}
	}

	if !upstreamReplaced {
		return renderDefaultLinkedDAE(cnPort, remotePort)
	}

	res := strings.Join(out, "\n")
	if !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

// EnsureRoutingBypassForMosdns injects the loop-prevention rule
// `pname(mosdns) && dport(53) -> direct(must) # managed: mosdns-backend`
// right after the `routing {` opening line in a 30-routing.dae file.
// If content already contains `pname(mosdns)` (case-insensitive) or has no
// `routing {` block, it returns (content, false).
func EnsureRoutingBypassForMosdns(content string) (string, bool) {
	if strings.Contains(strings.ToLower(content), "pname(mosdns)") {
		return content, false
	}

	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	hasTrailingNewline := strings.HasSuffix(content, "\n")
	lines := splitLines(content)

	insertAfterIdx := -1
	blockIndent := ""
	awaitOpenBrace := false

	for i, rawLine := range lines {
		trimmed := strings.TrimSpace(stripLineComment(rawLine))
		if awaitOpenBrace {
			if trimmed == "" {
				continue
			}
			if strings.Contains(trimmed, "{") {
				insertAfterIdx = i
				break
			}
			awaitOpenBrace = false
		}
		if isBlockHeader(trimmed, "routing") {
			blockIndent = leadingWhitespace(rawLine)
			if strings.Contains(trimmed, "{") {
				insertAfterIdx = i
				break
			}
			awaitOpenBrace = true
		}
	}

	if insertAfterIdx < 0 {
		return content, false
	}

	ruleIndent := blockIndent + "    "
	for j := insertAfterIdx + 1; j < len(lines); j++ {
		trimmed := strings.TrimSpace(lines[j])
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "}") {
			break
		}
		candidate := leadingWhitespace(lines[j])
		if len(candidate) > len(blockIndent) {
			ruleIndent = candidate
		}
		break
	}

	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertAfterIdx+1]...)
	out = append(out, ruleIndent+mosdnsRoutingBypassLine)
	out = append(out, lines[insertAfterIdx+1:]...)

	res := strings.Join(out, eol)
	if hasTrailingNewline {
		res += eol
	}
	return res, true
}

// RemoveRoutingBypassForMosdns removes any line matching the managed mosdns
// loop-prevention bypass rule (`pname(mosdns) && dport(53) -> direct(must)`,
// with or without the `# managed: mosdns-backend` comment).
func RemoveRoutingBypassForMosdns(content string) (string, bool) {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	hasTrailingNewline := strings.HasSuffix(content, "\n")
	lines := splitLines(content)

	out := make([]string, 0, len(lines))
	changed := false
	for _, rawLine := range lines {
		code, _ := splitCodeAndComment(rawLine)
		if reMosdnsRoutingBypass.MatchString(strings.TrimSpace(code)) {
			changed = true
			continue
		}
		out = append(out, rawLine)
	}

	if !changed {
		return content, false
	}

	res := strings.Join(out, eol)
	if hasTrailingNewline && len(out) > 0 {
		res += eol
	}
	return res, true
}

func renderDefaultLinkedDAE(cnPort, remotePort int) string {
	return fmt.Sprintf(`%s
# DNS upstream and routing configuration (managed by mosdns backend)

dns {
    bind: 'tcp+udp://0.0.0.0:53'
    ipversion_prefer: 4
    max_cache_size: 262144
    optimistic_cache: true
    optimistic_cache_ttl: 86400
    optimistic_stale_reply_ttl: 30
    upstream {
        mosdns_cn: 'udp://127.0.0.1:%d' -> direct
        mosdns_remote: 'udp://127.0.0.1:%d' -> direct
    }
    routing {
        request {
            qtype(AAAA, HTTPS) -> reject
            qname(geosite:tencent, geosite:apple-cn, suffix:push.apple.com) -> mosdns_cn
            qname(geosite:category-ads-all) -> reject
            qname(geosite:cn) -> mosdns_cn
            qname(geosite:geolocation-!cn) -> mosdns_remote
            fallback: mosdns_remote
        }
        response {
            upstream(mosdns_remote) -> accept
            ip(geoip:private) && !qname(geosite:cn) -> mosdns_remote
            fallback: accept
        }
    }
}
`, mosdnsLinkMarker, cnPort, remotePort)
}

func rewriteRequestLine(code, comment string, mapTarget func(string) string) string {
	if m := reFallbackLine.FindStringSubmatch(code); m != nil {
		prefix, target, tail := m[1], m[2], m[3]
		lt := strings.ToLower(strings.TrimSpace(target))
		if lt == "reject" || lt == "asis" {
			return code + comment
		}
		return prefix + "mosdns_remote" + tail + comment
	}

	if idx := lastArrowOutsideQuotes(code); idx >= 0 {
		lhs := code[:idx]
		rhs := code[idx+2:]
		rhsTrim := strings.TrimSpace(rhs)
		if rhsTrim == "" {
			return code + comment
		}
		mapped := mapTarget(rhsTrim)
		trailing := trailingWhitespace(rhs)
		return lhs + "-> " + mapped + trailing + comment
	}

	return code + comment
}

func rewriteResponseLine(code, comment string, mapTarget func(string) string) string {
	rewritten := reUpstreamCall.ReplaceAllStringFunc(code, func(match string) string {
		sub := reUpstreamCall.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		parts := strings.Split(sub[1], ",")
		seen := make(map[string]struct{}, len(parts))
		mapped := make([]string, 0, len(parts))
		for _, p := range parts {
			name := strings.TrimSpace(p)
			if name == "" {
				continue
			}
			t := mapTarget(name)
			if _, ok := seen[t]; ok {
				continue
			}
			seen[t] = struct{}{}
			mapped = append(mapped, t)
		}
		if len(mapped) == 0 {
			return match
		}
		return "upstream(" + strings.Join(mapped, ", ") + ")"
	})

	if m := reFallbackLine.FindStringSubmatch(rewritten); m != nil {
		prefix, target, tail := m[1], m[2], m[3]
		lt := strings.ToLower(strings.TrimSpace(target))
		if lt == "accept" || lt == "reject" || lt == "asis" {
			return rewritten + comment
		}
		return prefix + mapTarget(target) + tail + comment
	}

	if idx := lastArrowOutsideQuotes(rewritten); idx >= 0 {
		lhs := rewritten[:idx]
		rhs := rewritten[idx+2:]
		rhsTrim := strings.TrimSpace(rhs)
		if rhsTrim == "" {
			return rewritten + comment
		}
		lt := strings.ToLower(rhsTrim)
		if lt == "accept" || lt == "reject" || lt == "asis" {
			return rewritten + comment
		}
		mapped := mapTarget(rhsTrim)
		trailing := trailingWhitespace(rhs)
		return lhs + "-> " + mapped + trailing + comment
	}

	return rewritten + comment
}

func parseUpstreamLine(line string) (name, addr string, ok bool) {
	colon := strings.IndexByte(line, ':')
	if colon <= 0 {
		return "", "", false
	}
	name = strings.TrimSpace(line[:colon])
	if name == "" || strings.ContainsAny(name, " \t{}") {
		return "", "", false
	}
	rest := strings.TrimSpace(line[colon+1:])
	if rest == "" {
		return "", "", false
	}
	if arrow := lastArrowOutsideQuotes(rest); arrow >= 0 {
		rest = strings.TrimSpace(rest[:arrow])
	}
	rest = strings.Trim(rest, `"'`)
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", "", false
	}
	return name, rest, true
}

func isBlockHeader(trimmed, keyword string) bool {
	if !strings.HasPrefix(trimmed, keyword) {
		return false
	}
	rest := strings.TrimSpace(trimmed[len(keyword):])
	return rest == "{" || rest == ""
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func stripLineComment(line string) string {
	code, _ := splitCodeAndComment(line)
	return code
}

func splitCodeAndComment(line string) (code, comment string) {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '#' {
			return line[:i], line[i:]
		}
	}
	return line, ""
}

func lastArrowOutsideQuotes(s string) int {
	var quote byte
	last := -1
	for i := 0; i+1 < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '-' && s[i+1] == '>' {
			last = i
			i++
		}
	}
	return last
}

func countBraces(s string) int {
	var quote byte
	delta := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		switch ch {
		case '{':
			delta++
		case '}':
			delta--
		}
	}
	return delta
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func trailingWhitespace(s string) string {
	i := len(s)
	for i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
		i--
	}
	return s[i:]
}
