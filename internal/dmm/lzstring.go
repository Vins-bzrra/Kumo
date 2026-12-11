package dmm

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// Alfabeto do compressToEncodedURIComponent do lz-string, que o DMM usa no link da hashlist.
const uriAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+-$"

var errCorrupt = errors.New("lz-string: dados corrompidos")

// decompressURI desfaz o LZString.compressToEncodedURIComponent.
func decompressURI(s string) (string, error) {
	s = strings.ReplaceAll(s, " ", "+")
	vals := make([]int, len(s))
	for i := 0; i < len(s); i++ {
		v := strings.IndexByte(uriAlphabet, s[i])
		if v < 0 {
			return "", errCorrupt
		}
		vals[i] = v
	}
	return decompress(vals, 32)
}

// decompress é o _decompress do lz-string, devolvendo o texto (UTF-16 → UTF-8).
func decompress(vals []int, resetValue int) (string, error) {
	if len(vals) == 0 {
		return "", nil
	}
	pos, index := resetValue, 1
	val := vals[0]
	readBits := func(n int) (int, error) {
		bits, power, maxp := 0, 1, 1<<n
		for power != maxp {
			resb := val & pos
			pos >>= 1
			if pos == 0 {
				pos = resetValue
				if index >= len(vals) {
					return 0, errCorrupt
				}
				val = vals[index]
				index++
			}
			if resb > 0 {
				bits |= power
			}
			power <<= 1
		}
		return bits, nil
	}

	dict := [][]uint16{{0}, {1}, {2}}
	enlargeIn, numBits := 4, 3
	next, err := readBits(2)
	if err != nil {
		return "", err
	}
	var c []uint16
	switch next {
	case 0, 1:
		v, err := readBits(8 << next)
		if err != nil {
			return "", err
		}
		c = []uint16{uint16(v)}
	case 2:
		return "", nil
	}
	dict = append(dict, c)
	w := c
	out := append([]uint16(nil), c...)
	for {
		cc, err := readBits(numBits)
		if err != nil {
			return "", err
		}
		switch cc {
		case 0, 1:
			v, err := readBits(8 << cc)
			if err != nil {
				return "", err
			}
			dict = append(dict, []uint16{uint16(v)})
			cc = len(dict) - 1
			enlargeIn--
		case 2:
			return string(utf16.Decode(out)), nil
		}
		if enlargeIn == 0 {
			enlargeIn = 1 << numBits
			numBits++
		}
		var entry []uint16
		switch {
		case cc < len(dict):
			entry = dict[cc]
		case cc == len(dict):
			entry = append(append([]uint16(nil), w...), w[0])
		default:
			return "", errCorrupt
		}
		out = append(out, entry...)
		dict = append(dict, append(append([]uint16(nil), w...), entry[0]))
		enlargeIn--
		w = entry
		if enlargeIn == 0 {
			enlargeIn = 1 << numBits
			numBits++
		}
	}
}
