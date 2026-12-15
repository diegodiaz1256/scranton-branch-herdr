package connect

// pkt-lines of the git push protocol (gitprotocol-pack): the server's ref
// advertisement and the client's ref update commands, both plain text
// before the pack. The supervisor reads them in transit to enforce what an
// agent may push. Anything it cannot read is refused.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"scranton-branch-herdr/internal/office"
)

const (
	pktData  = iota // a payload
	pktFlush        // 0000
	pktDelim        // 0001
	pktEnd          // 0002
)

const maxPkt = 65520

// readPkt reads one pkt-line: its raw bytes, kind and payload.
func readPkt(r io.Reader) (raw, payload []byte, kind int, err error) {
	var h [4]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return nil, nil, 0, err
	}
	n, perr := strconv.ParseUint(string(h[:]), 16, 32)
	if perr != nil {
		return nil, nil, 0, fmt.Errorf("bad pkt-line length %q", h[:])
	}
	switch {
	case n == 0:
		return h[:], nil, pktFlush, nil
	case n == 1:
		return h[:], nil, pktDelim, nil
	case n == 2:
		return h[:], nil, pktEnd, nil
	case n < 4 || n > maxPkt:
		return nil, nil, 0, fmt.Errorf("bad pkt-line length %d", n)
	}
	raw = make([]byte, n)
	copy(raw, h[:])
	if _, err = io.ReadFull(r, raw[4:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, nil, 0, err
	}
	return raw, raw[4:], pktData, nil
}

// PktLine encodes a payload (tests, messages).
func PktLine(s string) []byte { return []byte(fmt.Sprintf("%04x%s", len(s)+4, s)) }

var pktFlushLine = []byte("0000")

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func zeroOID(s string) bool { return strings.Trim(s, "0") == "" }

// PushCmd is one ref update of a push.
type PushCmd struct{ Old, New, Ref string }

// Delete says the update removes the ref.
func (c PushCmd) Delete() bool { return zeroOID(c.New) }

// parsePushCommands reads the commands a client sent before its pack,
// the pkt-lines up to the flush. raw is everything read (to send on once
// allowed). Signed pushes (push-cert) are refused: their commands sit
// inside a certificate that is not read here.
func parsePushCommands(r io.Reader) (cmds []PushCmd, raw []byte, err error) {
	var buf bytes.Buffer
	total := 0
	for {
		pk, payload, kind, e := readPkt(r)
		if e != nil {
			return nil, nil, fmt.Errorf("reading the push commands: %v", e)
		}
		buf.Write(pk)
		if total += len(pk); total > 1<<20 || len(cmds) > 2000 {
			return nil, nil, errors.New("too many push commands")
		}
		if kind == pktFlush {
			return cmds, buf.Bytes(), nil
		}
		if kind != pktData {
			return nil, nil, errors.New("unexpected delimiter among the push commands")
		}
		line := string(payload)
		if i := strings.IndexByte(line, 0); i >= 0 {
			line = line[:i] // the capabilities
		}
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "push-cert") {
			return nil, nil, errors.New("signed pushes (push-cert) are not supported through the office")
		}
		if strings.HasPrefix(line, "shallow ") {
			continue
		}
		f := strings.Split(line, " ")
		if len(f) != 3 {
			return nil, nil, fmt.Errorf("unreadable push command %q", clip(line))
		}
		old, nw, ref := f[0], f[1], f[2]
		if (len(old) != 40 && len(old) != 64) || !isHex(old, len(old)) || !isHex(nw, len(old)) {
			return nil, nil, fmt.Errorf("unreadable object ids in %q", clip(line))
		}
		if !strings.HasPrefix(ref, "refs/") || len(ref) > 300 || strings.Contains(ref, "..") || strings.ContainsAny(ref, "\x00\\ ~^:?*[") {
			return nil, nil, fmt.Errorf("unacceptable ref name %q", clip(ref))
		}
		for _, c := range ref {
			if c < 0x20 || c == 0x7f {
				return nil, nil, fmt.Errorf("unacceptable ref name %q", clip(ref))
			}
		}
		cmds = append(cmds, PushCmd{old, nw, ref})
	}
}

func clip(s string) string {
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 {
			return '?'
		}
		return r
	}, s)
}

// Advert is the ref advertisement of a receive-pack server.
type Advert map[string]string // ref → oid

// readAdvert copies the server's advertisement (up to its flush) to w as
// it arrives and records the refs. Version 1 and the empty repository's
// capabilities^{} line are read.
func readAdvert(r io.Reader, w io.Writer) (Advert, error) {
	adv := Advert{}
	for {
		pk, payload, kind, err := readPkt(r)
		if err != nil {
			return adv, err
		}
		if _, err := w.Write(pk); err != nil {
			return adv, err
		}
		if kind == pktFlush {
			return adv, nil
		}
		if kind != pktData {
			continue
		}
		line := string(payload)
		if i := strings.IndexByte(line, 0); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "version ") || strings.HasPrefix(line, "ERR ") {
			continue
		}
		oid, ref, ok := strings.Cut(line, " ")
		if !ok || (len(oid) != 40 && len(oid) != 64) || !isHex(oid, len(oid)) {
			continue // not a ref line: nothing recorded (an unknown ref then fails the old-id check)
		}
		adv[ref] = oid
	}
}

// CheckPush applies a write rule to the commands: every ref allowed, and
// every old id the one the server advertised (a client that names another
// is guessing or lying; the server would refuse it too). A deletion needs
// AllowDelete. Force pushes cannot be told apart here: the objects are not
// yet known. why says the first refusal.
func CheckPush(rule office.GitRule, agent string, cmds []PushCmd, adv Advert) (ok bool, why string) {
	for _, c := range cmds {
		if ok, why := rule.RefAllowed(agent, c.Ref, c.Delete()); !ok {
			return false, why
		}
		have, advertised := adv[c.Ref]
		switch {
		case zeroOID(c.Old) && advertised && !zeroOID(have):
			return false, c.Ref + " exists: a new-ref command for it is not what the server advertised"
		case !zeroOID(c.Old) && (!advertised || have != c.Old):
			return false, "old id of " + c.Ref + " is not the one the server advertised"
		}
	}
	return true, ""
}
