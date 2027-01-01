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
	w, err := parseWav(b)
	if err != nil {
		return nil, 0, err
	}
	taps, err := w.channel(channel)
	return taps, w.rate, err
}

type wavFile struct {
	rate, channels, size int // size of one sample in bytes
	data                 []byte
	sample               func([]byte) float64
}

func (w *wavFile) frames() int {
	if w.channels == 0 {
		return 0
	}
	return len(w.data) / (w.size * w.channels)
}

func parseWav(b []byte) (*wavFile, error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, errors.New("not a WAV file")
	}
	le := binary.LittleEndian
	var format, channels, bits, rate int
	var data []byte
	seen := map[string]bool{}
	for p := 12; p+8 <= len(b); {
		id, n := string(b[p:p+4]), int(le.Uint32(b[p+4:]))
		p += 8
		if n > len(b)-p {
			return nil, fmt.Errorf("file is cut off: chunk %q needs %d bytes, %d left", id, n, len(b)-p)
		}
		c := b[p : p+n]
		if seen[id] && (id == "fmt " || id == "data") {
			return nil, fmt.Errorf("more than one %q chunk", id)
		}
		seen[id] = true
		switch id {
		case "fmt ":
			if n < 16 {
				return nil, errors.New("invalid format chunk")
			}
			format, channels = int(le.Uint16(c)), int(le.Uint16(c[2:]))
			rate, bits = int(le.Uint32(c[4:])), int(le.Uint16(c[14:]))
			if align := int(le.Uint16(c[12:])); align*8 != channels*bits {
				return nil, fmt.Errorf("padded samples are not supported: %d bytes per frame for %d x %d bits", align, channels, bits)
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
		return nil, fmt.Errorf("unsupported WAV format %d with %d bits", format, bits)
	}
	return &wavFile{rate, channels, bits / 8, data, sample}, nil
}

// channel returns one channel as floats.
func (w *wavFile) channel(channel int) ([]float64, error) {
	if channel < 0 || channel >= w.channels {
		return nil, fmt.Errorf("channel %d requested, file has %d", channel, w.channels)
	}
	out := make([]float64, w.frames())
	silent := true
	for i := range out {
		v := w.sample(w.data[(i*w.channels+channel)*w.size:])
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("sample %d is not a valid number", i)
		}
		silent = silent && v == 0
		out[i] = v
	}
	if silent {
		return nil, errors.New("filter is empty or all zeros, it would mute the channel")
	}
	return out, nil
}

// wav64 is a mono WAV file with 64-bit float samples.
func wav64(rate int, taps []float64) []byte {
	le := binary.LittleEndian
	b := append(make([]byte, 0, 44+8*len(taps)), "RIFF"...)
	b = le.AppendUint32(b, uint32(36+8*len(taps)))
	b = append(b, "WAVEfmt "...)
	b = le.AppendUint32(b, 16)
	b = le.AppendUint16(b, 3)
	b = le.AppendUint16(b, 1)
	b = le.AppendUint32(b, uint32(rate))
	b = le.AppendUint32(b, uint32(rate*8))
	b = le.AppendUint16(b, 8)
	b = le.AppendUint16(b, 64)
	b = append(b, "data"...)
	b = le.AppendUint32(b, uint32(8*len(taps)))
	for _, v := range taps {
		b = le.AppendUint64(b, math.Float64bits(v))
	}
	return b
}
