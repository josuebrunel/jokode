package reasoning

import "testing"

func mergeSegments(segs []Segment) []Segment {
	var out []Segment
	for _, seg := range segs {
		if n := len(out); n > 0 && out[n-1].Kind == seg.Kind {
			out[n-1].Text += seg.Text
			continue
		}
		out = append(out, seg)
	}
	return out
}

func TestThoughtTagParserSplitsAcrossChunks(t *testing.T) {
	p := &Parser{}
	var segs []Segment
	for _, chunk := range []string{"<tho", "ught>secret", " plan</tho", "ught>Hello", " world"} {
		segs = append(segs, p.Feed(chunk)...)
	}
	segs = append(segs, p.Flush()...)
	segs = mergeSegments(segs)
	if len(segs) != 2 {
		t.Fatalf("segments = %+v, want thought + visible", segs)
	}
	if segs[0].Kind != Thought || segs[0].Text != "secret plan" {
		t.Errorf("thought segment = %+v", segs[0])
	}
	if segs[1].Kind != Visible || segs[1].Text != "Hello world" {
		t.Errorf("visible segment = %+v", segs[1])
	}
}
