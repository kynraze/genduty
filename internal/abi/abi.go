// Package abi encodes and decodes the small set of Solidity ABI shapes genduty needs:
// static arguments (address, uint), static return words and a single dynamic address[].
package abi

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"

	"golang.org/x/crypto/sha3"
)

// Keccak256 is Ethereum's hash (the pre-standard Keccak, not FIPS SHA3).
func Keccak256(b []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(b)
	return h.Sum(nil)
}

// Topic is the event topic0 for a signature such as "VoteCommitted(bytes32,address,bool)".
func Topic(sig string) string { return "0x" + hex.EncodeToString(Keccak256([]byte(sig))) }

// AddressTopic left-pads an address to a 32-byte indexed topic.
func AddressTopic(addr string) string {
	return "0x" + strings.Repeat("0", 24) + strings.ToLower(strings.TrimPrefix(addr, "0x"))
}

// Call builds call data: the selector of sig followed by its static arguments.
// Arguments may be an address string ("0x…") or an unsigned integer (uint64).
func Call(sig string, args ...any) (string, error) {
	var b strings.Builder
	b.WriteString("0x")
	b.WriteString(hex.EncodeToString(Keccak256([]byte(sig))[:4]))
	for _, a := range args {
		switch v := a.(type) {
		case string:
			s := strings.TrimPrefix(strings.ToLower(v), "0x")
			if len(s) != 40 {
				return "", fmt.Errorf("abi: bad address %q", v)
			}
			if _, err := hex.DecodeString(s); err != nil {
				return "", fmt.Errorf("abi: bad address %q", v)
			}
			b.WriteString(strings.Repeat("0", 24) + s)
		case uint64:
			fmt.Fprintf(&b, "%064x", v)
		default:
			return "", fmt.Errorf("abi: unsupported argument %T", a)
		}
	}
	return b.String(), nil
}

// MustCall is Call for arguments known to be valid at compile time.
func MustCall(sig string, args ...any) string {
	s, err := Call(sig, args...)
	if err != nil {
		panic(err)
	}
	return s
}

// Words splits hex return data into 32-byte words.
func Words(data string) ([][]byte, error) {
	raw, err := hex.DecodeString(strings.TrimPrefix(data, "0x"))
	if err != nil {
		return nil, fmt.Errorf("abi: %w", err)
	}
	if len(raw)%32 != 0 {
		return nil, fmt.Errorf("abi: return data is %d bytes, not a multiple of 32", len(raw))
	}
	out := make([][]byte, len(raw)/32)
	for i := range out {
		out[i] = raw[i*32 : (i+1)*32]
	}
	return out, nil
}

// Uint reads a word as an unsigned integer.
func Uint(w []byte) *big.Int { return new(big.Int).SetBytes(w) }

// Uint64 reads a word that must fit in 64 bits.
func Uint64(w []byte) (uint64, error) {
	n := Uint(w)
	if !n.IsUint64() {
		return 0, fmt.Errorf("abi: value %s overflows uint64", n)
	}
	return n.Uint64(), nil
}

// Address reads a word as a lower-case 0x address.
func Address(w []byte) string { return "0x" + hex.EncodeToString(w[12:]) }

// Bool reads a word as a boolean.
func Bool(w []byte) bool { return w[31] != 0 }

// TupleString reads field i, a string, of a single returned tuple that has
// dynamic fields, such as getIdentity() returns (tuple(string moniker, ...)).
func TupleString(data string, i int) (string, error) {
	raw, err := hex.DecodeString(strings.TrimPrefix(data, "0x"))
	if err != nil {
		return "", fmt.Errorf("abi: %w", err)
	}
	word := func(at uint64) (uint64, error) {
		if at+32 > uint64(len(raw)) {
			return 0, fmt.Errorf("abi: read past the end")
		}
		return Uint64(raw[at : at+32])
	}
	tuple, err := word(0)
	if err != nil {
		return "", err
	}
	off, err := word(tuple + uint64(i)*32)
	if err != nil {
		return "", err
	}
	start := tuple + off
	n, err := word(start)
	if err != nil || start+32+n > uint64(len(raw)) {
		return "", fmt.Errorf("abi: bad string")
	}
	return string(raw[start+32 : start+32+n]), nil
}

// AddressArray decodes return data holding exactly one dynamic address[].
func AddressArray(data string) ([]string, error) {
	w, err := Words(data)
	if err != nil {
		return nil, err
	}
	if len(w) < 2 {
		return nil, fmt.Errorf("abi: address[] needs at least 2 words, got %d", len(w))
	}
	off, err := Uint64(w[0])
	if err != nil || off%32 != 0 || off/32 >= uint64(len(w)) {
		return nil, fmt.Errorf("abi: bad array offset")
	}
	start := off / 32
	n, err := Uint64(w[start])
	if err != nil || start+1+n > uint64(len(w)) {
		return nil, fmt.Errorf("abi: bad array length")
	}
	out := make([]string, n)
	for i := uint64(0); i < n; i++ {
		out[i] = Address(w[start+1+i])
	}
	return out, nil
}
