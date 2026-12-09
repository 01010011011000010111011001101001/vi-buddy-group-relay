package main

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"math"
	"strings"
)

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

type Code [16]byte

func NewCode() (c Code, e error) { _, e = rand.Read(c[:]); return }
func (c Code) String() string {
	s := enc.EncodeToString(c[:])
	return "V6-" + s[:5] + "-" + s[5:10] + "-" + s[10:15] + "-" + s[15:20] + "-" + s[20:]
}
func Parse(s string) (c Code, e error) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !strings.HasPrefix(s, "V6-") {
		return c, errors.New("Use a room code from VI Buddy 0.13 on both PCs.")
	}
	s = strings.Join(strings.Fields(strings.ReplaceAll(s[3:], "-", "")), "")
	b, err := enc.DecodeString(s)
	if err != nil || len(b) != len(c) || enc.EncodeToString(b) != s {
		return c, errors.New("Paste a valid VI Buddy room code.")
	}
	copy(c[:], b)
	return
}

const payloadSize = 56

func validPose(b []byte) bool {
	if len(b) != payloadSize || string(b[:4]) != "VIB6" || binary.BigEndian.Uint32(b[40:44]) > 6 {
		return false
	}
	clip := binary.BigEndian.Uint32(b[48:52])
	phase := math.Float32frombits(binary.BigEndian.Uint32(b[52:56]))
	return clip <= 255 && phase >= 0 && phase <= 1 && (clip != 0 || phase == 0)
}
