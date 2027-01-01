package importer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
)

// readWav returns one channel of a WAV file as floats, and its sample rate.
func readWav(path string, channel int) ([]float64, int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a WAV file")
	}
	le := binary.LittleEndian
	var format, channels, bits, rate int
	var data []byte
	seen := map[string]bool{}
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(le.Uint32(b[p+4:]))
		p += 8
		if n > len(b)-p {
			return nil, 0, fmt.Errorf("file is cut off: chunk %q needs %d bytes, %d left", id, n, len(b)-p)
		}
		c := b[p : p+n]
		if seen[id] && (id == "fmt " || id == "data") {
			return nil, 0, fmt.Errorf("more than one %q chunk", id)
		}
		seen[id] = true
		switch id {
		case "fmt ":
			if n < 16 {
				return nil, 0, errors.New("invalid format chunk")
			}
			format, channels = int(le.Uint16(c)), int(le.Uint16(c[2:]))
			rate, bits = int(le.Uint32(c[4:])), int(le.Uint16(c[14:]))
			if align := int(le.Uint16(c[12:])); align*8 != channels*bits {
				return nil, 0, fmt.Errorf("padded samples are not supported: %d bytes per frame for %d x %d bits", align, channels, bits)
			}
			if format == 0xFFFE && n >= 26 { // extensible: the real format is in the GUID
				format = int(le.Uint16(c[24:]))
			}
		case "data":
			data = c
		}
		p += n + n&1
	}
	var sample func([]byte) float64
	switch {
	case format == 3 && bits == 32:
		sample = func(s []byte) float64 { return float64(math.Float32frombits(le.Uint32(s))) }
	case format == 3 && bits == 64:
		sample = func(s []byte) float64 { return math.Float64frombits(le.Uint64(s)) }
	case format == 1 && bits == 16:
		sample = func(s []byte) float64 { return float64(int16(le.Uint16(s))) / (1 << 15) }
	case format == 1 && bits == 24:
		sample = func(s []byte) float64 {
			return float64(int32(uint32(s[0])<<8|uint32(s[1])<<16|uint32(s[2])<<24)) / (1 << 31)
		}
	case format == 1 && bits == 32:
		sample = func(s []byte) float64 { return float64(int32(le.Uint32(s))) / (1 << 31) }
	default:
		return nil, 0, fmt.Errorf("unsupported WAV format %d with %d bits", format, bits)
	}
	if channel < 0 || channel >= channels {
		return nil, 0, fmt.Errorf("channel %d requested, file has %d", channel, channels)
	}
	size := bits / 8
	frame := size * channels
	out := make([]float64, len(data)/frame)
	silent := true
	for i := range out {
		v := sample(data[i*frame+channel*size:])
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, 0, fmt.Errorf("sample %d is not a valid number", i)
		}
		silent = silent && v == 0
		out[i] = v
	}
	if silent {
		return nil, 0, errors.New("filter is empty or all zeros, it would mute the channel")
	}
	return out, rate, nil
}
