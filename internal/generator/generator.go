// Package generator builds the complete CamillaDSP configuration: a filtered
// path on fader Aux1 and an unfiltered path on fader Aux2, mixed to the output.
package generator

import (
	"encoding/json"
	"fmt"

	"easycamilla/internal/analysis"
	"easycamilla/internal/importer"
)

// MainRampMs is the fade around a change of profile.
const MainRampMs = 100.0

const (
	FaderFiltered = 1 // Aux1
	FaderBypass   = 2 // Aux2

	CaptureNode  = "easycamilla-capture"
	PlaybackNode = "easycamilla-playback"
)

type Options struct {
	RampMs       float64
	BypassOffset float64 // dB on top of the loudness trim
	NoMatch      bool
	ChunkSize    int
}

type obj = map[string]any

// BypassGain is the level of the bypass path relative to the input, without
// headroom attenuation. Bypass is never louder than the original sound.
func BypassGain(a analysis.Result, o Options) float64 {
	if o.NoMatch {
		return 0
	}
	return min(-a.Attenuation, a.Trim+o.BypassOffset)
}

// Config returns the configuration as JSON, which is also valid YAML.
func Config(p *importer.Profile, a analysis.Result, o Options) ([]byte, error) {
	n := len(p.Channels)
	typed := func(t string, params obj) obj { return obj{"type": t, "parameters": params} }
	volume := func(fader string) obj {
		return typed("Volume", obj{"fader": fader, "ramp_time": o.RampMs, "limit": 0.0})
	}
	filters := obj{
		"app_headroom": typed("Gain", obj{"gain": a.Attenuation, "scale": "dB"}),
		"app_trim":     typed("Gain", obj{"gain": BypassGain(a, o), "scale": "dB"}),
		"app_align":    typed("Delay", obj{"delay": a.AlignSamples, "unit": "samples"}),
		"app_filtered": volume("Aux1"),
		"app_bypass":   volume("Aux2"),
	}
	source := func(ch int) obj { return obj{"channel": ch, "gain": 0.0, "scale": "dB"} }
	step := func(channels []int, names ...string) obj {
		return obj{"type": "Filter", "channels": channels, "names": names, "bypassed": false}
	}
	var all, bypass []int
	var split, sum []obj
	var filtered []obj
	for ch, chain := range p.Channels {
		all = append(all, ch)
		bypass = append(bypass, n+ch)
		sum = append(sum, obj{"dest": ch, "sources": []obj{source(ch), source(n + ch)}})
		var names []string
		for _, f := range chain {
			def := typed("Delay", obj{"delay": f.Delay, "unit": "samples"})
			if f.Taps != nil {
				def = typed("Conv", obj{"type": "Wav", "filename": f.Path})
			}
			if len(f.Name) >= 4 && f.Name[:4] == "app_" {
				return nil, fmt.Errorf("filter name %q is reserved", f.Name)
			}
			filters[f.Name] = def
			names = append(names, f.Name)
		}
		filtered = append(filtered, step([]int{ch}, append(names, "app_filtered")...))
	}
	for dest := range 2 * n {
		split = append(split, obj{"dest": dest, "sources": []obj{source(dest % n)}})
	}
	pipeline := []obj{step(all, "app_headroom"), {"type": "Mixer", "name": "app_split"}}
	pipeline = append(pipeline, filtered...)
	pipeline = append(pipeline, step(bypass, "app_trim", "app_align", "app_bypass"), obj{"type": "Mixer", "name": "app_sum"})
	device := func(name, description string) obj {
		return obj{"type": "PipeWire", "channels": n, "node_name": name, "node_description": description, "node_group_name": "easycamilla"}
	}
	return json.MarshalIndent(obj{
		"title": p.Name,
		"devices": obj{
			"samplerate": p.Rate, "chunksize": o.ChunkSize,
			// The engine allows +50 dB by default, for any local program.
			"volume_limit":     0.0,
			"volume_ramp_time": MainRampMs,
			"capture":          device(CaptureNode, "EasyCamilla input"),
			"playback":         device(PlaybackNode, "EasyCamilla output"),
		},
		"filters": filters,
		"mixers": obj{
			"app_split": obj{"channels": obj{"in": n, "out": 2 * n}, "mapping": split},
			"app_sum":   obj{"channels": obj{"in": 2 * n, "out": n}, "mapping": sum},
		},
		"pipeline": pipeline,
	}, "", "  ")
}
