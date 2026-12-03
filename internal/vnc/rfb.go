package vnc

import (
	"context"
	"crypto/des"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	secTypeInvalid  byte = 0
	secTypeNone     byte = 1
	secTypeVNCAuth  byte = 2
	secTypeVeNCrypt byte = 19

	veNCryptPlain     uint32 = 256
	veNCryptTLSNone   uint32 = 257
	veNCryptTLSVnc    uint32 = 258
	veNCryptTLSPlain  uint32 = 259
	veNCryptX509None  uint32 = 260
	veNCryptX509Vnc   uint32 = 261
	veNCryptX509Plain uint32 = 262

	maxRFBReasonLen = 4096
)

// AuthErrorCode identifies why VNC authentication could not complete.
type AuthErrorCode string

const (
	AuthCodeRequired AuthErrorCode = "vnc_auth_required"
	AuthCodeFailed   AuthErrorCode = "vnc_auth_failed"
)

// AuthMode indicates which credential fields the UI should prompt for.
type AuthMode string

const (
	AuthModeVNCPassword      AuthMode = "vnc_password"
	AuthModeUsernamePassword AuthMode = "username_password"
)

// AuthError is returned when the remote VNC server requires credentials or rejects provided ones.
type AuthError struct {
	Code     AuthErrorCode
	AuthMode AuthMode
	Message  string
}

func (e *AuthError) Error() string {
	return e.Message
}

// errRetryWithoutVeNCrypt signals that VeNCrypt only offered unsupported ADH subtypes
// while the server also advertised standard VncAuth/None, so the caller may reconnect
// once and select the non-VeNCrypt security type.
var errRetryWithoutVeNCrypt = errors.New("retry rfb handshake without vencrypt")

// HandshakeOptions configures the backend RFB 3.x authentication handshake.
type HandshakeOptions struct {
	Username        string
	Password        string
	IgnoreTLSVerify bool
	ServerName      string
	Tunneled        bool
	SkipVeNCrypt    bool
	Timeout         time.Duration
}

// HandshakeResult reports the negotiated RFB stream (possibly TLS-wrapped) positioned right before ClientInit.
type HandshakeResult struct {
	Conn         net.Conn
	RFBVersion   string
	SecurityType string
}

// PerformRFBHandshake executes RFB ProtocolVersion and Security Handshake on conn,
// returning a stream ready for ClientInit/ServerInit proxying.
func PerformRFBHandshake(ctx context.Context, conn net.Conn, opts HandshakeOptions) (*HandshakeResult, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	stopWatch := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer func() {
		stopWatch()
		_ = conn.SetDeadline(time.Time{})
	}()

	// 1. ProtocolVersion exchange (12 bytes: "RFB MMM.mmm\n").
	var verBuf [12]byte
	if _, err := io.ReadFull(conn, verBuf[:]); err != nil {
		return nil, fmt.Errorf("讀取 VNC RFB 版本標頭失敗: %w", err)
	}
	serverVer := string(verBuf[:])
	major, minor, err := parseRFBVersion(serverVer)
	if err != nil {
		return nil, err
	}
	if major != 3 {
		return nil, fmt.Errorf("不支援的 RFB 主版本: %q", strings.TrimSpace(serverVer))
	}

	clientMinor := 8
	if minor < 7 {
		clientMinor = 3
	} else if minor == 7 {
		clientMinor = 7
	}
	clientVer := fmt.Sprintf("RFB 003.%03d\n", clientMinor)
	if _, err := writeAll(conn, []byte(clientVer)); err != nil {
		return nil, fmt.Errorf("送出 RFB 版本失敗: %w", err)
	}

	// 2. Security type negotiation.
	var selected byte
	var offered []byte
	if clientMinor == 3 {
		var secU32 uint32
		if err := binary.Read(conn, binary.BigEndian, &secU32); err != nil {
			return nil, fmt.Errorf("讀取 RFB 3.3 安全類型失敗: %w", err)
		}
		if secU32 == 0 {
			reason := readRFBReason(conn)
			return nil, fmt.Errorf("VNC 伺服器拒絕連線: %s", reason)
		}
		if secU32 > 255 {
			return nil, fmt.Errorf("不支援的 RFB 3.3 安全類型 (%d)", secU32)
		}
		selected = byte(secU32)
		offered = []byte{selected}
	} else {
		var countBuf [1]byte
		if _, err := io.ReadFull(conn, countBuf[:]); err != nil {
			return nil, fmt.Errorf("讀取 VNC 安全類型數量失敗: %w", err)
		}
		count := int(countBuf[0])
		if count == 0 {
			reason := readRFBReason(conn)
			return nil, fmt.Errorf("VNC 伺服器拒絕連線: %s", reason)
		}
		offered = make([]byte, count)
		if _, err := io.ReadFull(conn, offered); err != nil {
			return nil, fmt.Errorf("讀取 VNC 安全類型清單失敗: %w", err)
		}

		selected = pickRFBSecurityType(offered, opts.Tunneled, opts.SkipVeNCrypt)
		if selected == secTypeInvalid {
			return nil, fmt.Errorf("遠端 VNC 伺服器未提供支援的驗證方式（伺服器支援類型: %v）", offered)
		}
		if _, err := writeAll(conn, []byte{selected}); err != nil {
			return nil, fmt.Errorf("選擇 VNC 安全類型失敗: %w", err)
		}
	}

	// 3. Execute selected security handshake.
	activeConn := conn
	secName := ""

	switch selected {
	case secTypeNone:
		secName = "None"
		if clientMinor >= 8 {
			if err := readSecurityResult(activeConn, AuthModeVNCPassword); err != nil {
				return nil, err
			}
		}

	case secTypeVNCAuth:
		secName = "VncAuth"
		if err := performVNCAuth(activeConn, opts.Password, clientMinor >= 8); err != nil {
			return nil, err
		}

	case secTypeVeNCrypt:
		hasClassicFallback := slices.Contains(offered, secTypeVNCAuth) || slices.Contains(offered, secTypeNone)
		upgradedConn, subName, err := performVeNCrypt(ctx, activeConn, opts, hasClassicFallback)
		if err != nil {
			return nil, err
		}
		activeConn = upgradedConn
		secName = subName

	default:
		return nil, fmt.Errorf("不支援的 VNC 安全類型 (%d)", selected)
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	return &HandshakeResult{
		Conn:         activeConn,
		RFBVersion:   strings.TrimSpace(clientVer),
		SecurityType: secName,
	}, nil
}

func parseRFBVersion(raw string) (int, int, error) {
	if len(raw) != 12 || !strings.HasPrefix(raw, "RFB ") || raw[7] != '.' || raw[11] != '\n' {
		return 0, 0, fmt.Errorf("遠端回傳非 VNC RFB 協定標頭: %q", strings.TrimSpace(raw))
	}
	major, err1 := strconv.Atoi(raw[4:7])
	minor, err2 := strconv.Atoi(raw[8:11])
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("無法解析 RFB 版本號: %q", strings.TrimSpace(raw))
	}
	return major, minor, nil
}

func pickRFBSecurityType(offered []byte, tunneled, skipVeNCrypt bool) byte {
	// When already tunneled over SSH, VncAuth/None are end-to-end encrypted by SSH
	// and avoid ADH-only VeNCrypt incompatibilities (e.g. default TigerVNC TLSVnc).
	if tunneled || skipVeNCrypt {
		if slices.Contains(offered, secTypeVNCAuth) {
			return secTypeVNCAuth
		}
		if slices.Contains(offered, secTypeNone) {
			return secTypeNone
		}
		if !skipVeNCrypt && slices.Contains(offered, secTypeVeNCrypt) {
			return secTypeVeNCrypt
		}
		return secTypeInvalid
	}

	// Direct TCP: try VeNCrypt first (for X509 TLS), falling back to VncAuth/None.
	if slices.Contains(offered, secTypeVeNCrypt) {
		return secTypeVeNCrypt
	}
	if slices.Contains(offered, secTypeVNCAuth) {
		return secTypeVNCAuth
	}
	if slices.Contains(offered, secTypeNone) {
		return secTypeNone
	}
	return secTypeInvalid
}

func performVNCAuth(conn net.Conn, password string, hasReason bool) error {
	var challenge [16]byte
	if _, err := io.ReadFull(conn, challenge[:]); err != nil {
		return fmt.Errorf("讀取 VNC 認證挑戰失敗: %w", err)
	}
	if password == "" {
		return &AuthError{
			Code:     AuthCodeRequired,
			AuthMode: AuthModeVNCPassword,
			Message:  "遠端 VNC 伺服器需要輸入密碼",
		}
	}

	resp, err := encryptVNCChallenge(challenge[:], password)
	if err != nil {
		return err
	}
	if _, err := writeAll(conn, resp); err != nil {
		return fmt.Errorf("送出 VNC 密碼回應失敗: %w", err)
	}
	if hasReason {
		return readSecurityResult(conn, AuthModeVNCPassword)
	}
	return readSecurityResultLegacy(conn, AuthModeVNCPassword)
}

// encryptVNCChallenge implements RFC 6143 §7.2.2 VNC Authentication (DES ECB with bit-reversed key bytes).
func encryptVNCChallenge(challenge []byte, password string) ([]byte, error) {
	if len(challenge) != 16 {
		return nil, fmt.Errorf("invalid VNC challenge length %d", len(challenge))
	}
	var key [8]byte
	pw := []byte(password)
	for i := 0; i < 8 && i < len(pw); i++ {
		key[i] = bits.Reverse8(pw[i])
	}
	block, err := des.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("init VNC DES cipher: %w", err)
	}
	out := make([]byte, 16)
	block.Encrypt(out[0:8], challenge[0:8])
	block.Encrypt(out[8:16], challenge[8:16])
	return out, nil
}

func performVeNCrypt(ctx context.Context, conn net.Conn, opts HandshakeOptions, hasClassicFallback bool) (net.Conn, string, error) {
	var ver [2]byte
	if _, err := io.ReadFull(conn, ver[:]); err != nil {
		return nil, "", fmt.Errorf("讀取 VeNCrypt 版本失敗: %w", err)
	}
	if ver[0] == 0 && ver[1] < 2 {
		return nil, "", fmt.Errorf("不支援的 VeNCrypt 版本 %d.%d", ver[0], ver[1])
	}
	// Request VeNCrypt 0.2.
	if _, err := writeAll(conn, []byte{0, 2}); err != nil {
		return nil, "", fmt.Errorf("送出 VeNCrypt 版本失敗: %w", err)
	}
	var status [1]byte
	if _, err := io.ReadFull(conn, status[:]); err != nil {
		return nil, "", fmt.Errorf("讀取 VeNCrypt 版本確認失敗: %w", err)
	}
	if status[0] != 0 {
		return nil, "", fmt.Errorf("遠端 VNC 伺服器不支援 VeNCrypt 0.2")
	}

	var countBuf [1]byte
	if _, err := io.ReadFull(conn, countBuf[:]); err != nil {
		return nil, "", fmt.Errorf("讀取 VeNCrypt 子類型數量失敗: %w", err)
	}
	count := int(countBuf[0])
	if count == 0 {
		return nil, "", errors.New("遠端 VNC 伺服器未提供任何 VeNCrypt 子類型")
	}
	subtypes := make([]uint32, count)
	for i := 0; i < count; i++ {
		if err := binary.Read(conn, binary.BigEndian, &subtypes[i]); err != nil {
			return nil, "", fmt.Errorf("讀取 VeNCrypt 子類型失敗: %w", err)
		}
	}

	chosen := pickVeNCryptSubtype(subtypes, opts.Username != "")
	if chosen == 0 {
		if hasClassicFallback {
			return nil, "", errRetryWithoutVeNCrypt
		}
		if hasOnlyADHSubtypes(subtypes) {
			return nil, "", errors.New("遠端 VNC 伺服器僅允許匿名 DH TLS (TLSVnc/TLSPlain)，Go TLS 不支援無憑證 ADH 套件；建議於伺服器啟用 VncAuth（搭配本工具 SSH 隧道即為加密連線）或配置 X509Vnc 憑證")
		}
		return nil, "", fmt.Errorf("遠端 VNC 伺服器未提供支援的 VeNCrypt 子類型: %v", subtypes)
	}

	if err := binary.Write(conn, binary.BigEndian, chosen); err != nil {
		return nil, "", fmt.Errorf("送出 VeNCrypt 子類型失敗: %w", err)
	}

	switch chosen {
	case veNCryptPlain:
		if err := performVeNCryptPlain(conn, opts.Username, opts.Password); err != nil {
			return nil, "", err
		}
		return conn, "VeNCrypt/Plain", nil

	case veNCryptX509None, veNCryptX509Vnc, veNCryptX509Plain:
		var ack [1]byte
		if _, err := io.ReadFull(conn, ack[:]); err != nil {
			return nil, "", fmt.Errorf("讀取 VeNCrypt X509 TLS 確認失敗: %w", err)
		}
		if ack[0] == 0 {
			return nil, "", errors.New("遠端 VNC 伺服器拒絕啟用 X509 TLS")
		}
		tlsCfg := &tls.Config{
			InsecureSkipVerify: opts.IgnoreTLSVerify,
			ServerName:         opts.ServerName,
			MinVersion:         tls.VersionTLS12,
		}
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return nil, "", fmt.Errorf("VNC X509 TLS 握手失敗: %w", err)
		}

		switch chosen {
		case veNCryptX509None:
			if err := readSecurityResult(tlsConn, AuthModeVNCPassword); err != nil {
				return nil, "", err
			}
			return tlsConn, "VeNCrypt/X509None", nil
		case veNCryptX509Vnc:
			if err := performVNCAuth(tlsConn, opts.Password, true); err != nil {
				return nil, "", err
			}
			return tlsConn, "VeNCrypt/X509Vnc", nil
		case veNCryptX509Plain:
			if err := performVeNCryptPlain(tlsConn, opts.Username, opts.Password); err != nil {
				return nil, "", err
			}
			return tlsConn, "VeNCrypt/X509Plain", nil
		}
	}

	return nil, "", fmt.Errorf("未處理的 VeNCrypt 子類型 (%d)", chosen)
}

func pickVeNCryptSubtype(subtypes []uint32, hasUsername bool) uint32 {
	if hasUsername {
		for _, candidate := range []uint32{veNCryptX509Plain, veNCryptX509Vnc, veNCryptX509None, veNCryptPlain} {
			if slices.Contains(subtypes, candidate) {
				return candidate
			}
		}
		return 0
	}
	for _, candidate := range []uint32{veNCryptX509Vnc, veNCryptX509None, veNCryptX509Plain, veNCryptPlain} {
		if slices.Contains(subtypes, candidate) {
			return candidate
		}
	}
	return 0
}

func hasOnlyADHSubtypes(subtypes []uint32) bool {
	if len(subtypes) == 0 {
		return false
	}
	for _, st := range subtypes {
		if st != veNCryptTLSNone && st != veNCryptTLSVnc && st != veNCryptTLSPlain {
			return false
		}
	}
	return true
}

func performVeNCryptPlain(conn net.Conn, username, password string) error {
	if username == "" || password == "" {
		return &AuthError{
			Code:     AuthCodeRequired,
			AuthMode: AuthModeUsernamePassword,
			Message:  "遠端 VNC 伺服器需要輸入帳號與密碼",
		}
	}
	uBytes := []byte(username)
	pBytes := []byte(password)
	hdr := make([]byte, 8+len(uBytes)+len(pBytes))
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(uBytes)))
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(pBytes)))
	copy(hdr[8:], uBytes)
	copy(hdr[8+len(uBytes):], pBytes)
	if _, err := writeAll(conn, hdr); err != nil {
		return fmt.Errorf("送出 VeNCrypt Plain 憑證失敗: %w", err)
	}
	return readSecurityResult(conn, AuthModeUsernamePassword)
}

func readSecurityResult(conn net.Conn, mode AuthMode) error {
	var res uint32
	if err := binary.Read(conn, binary.BigEndian, &res); err != nil {
		return fmt.Errorf("讀取 VNC 驗證結果失敗: %w", err)
	}
	if res == 0 {
		return nil
	}
	reason := readRFBReason(conn)
	if reason == "" {
		if res == 2 {
			reason = "驗證失敗次數過多，請稍後再試"
		} else {
			reason = "VNC 驗證失敗，請確認密碼或帳號是否正確"
		}
	}
	return &AuthError{
		Code:     AuthCodeFailed,
		AuthMode: mode,
		Message:  reason,
	}
}

func readSecurityResultLegacy(conn net.Conn, mode AuthMode) error {
	var res uint32
	if err := binary.Read(conn, binary.BigEndian, &res); err != nil {
		return fmt.Errorf("讀取 VNC 驗證結果失敗: %w", err)
	}
	if res == 0 {
		return nil
	}
	return &AuthError{
		Code:     AuthCodeFailed,
		AuthMode: mode,
		Message:  "VNC 驗證失敗，請確認密碼是否正確",
	}
}

func readRFBReason(conn net.Conn) string {
	var reasonLen uint32
	if err := binary.Read(conn, binary.BigEndian, &reasonLen); err != nil || reasonLen == 0 {
		return ""
	}
	if reasonLen > maxRFBReasonLen {
		reasonLen = maxRFBReasonLen
	}
	buf := make([]byte, reasonLen)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return ""
	}
	return strings.TrimSpace(string(buf))
}

func writeAll(w io.Writer, data []byte) (int, error) {
	total := 0
	for total < len(data) {
		n, err := w.Write(data[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}
