package reasoning

import "strings"

type SegmentKind int

const (
	Visible SegmentKind = iota
	Thought
)

type Segment struct {
	Kind SegmentKind
	Text string
}

// thoughtTagParser splits inline <thought>...</thought> sections out of
// streamed assistant content, holding back partial tags across chunks.
type Parser struct {
	inThought bool
	buf       string
}

const (
	thoughtOpenTag  = "<thought>"
	thoughtCloseTag = "</thought>"
)

func (p *Parser) Feed(chunk string) []Segment {
	p.buf += chunk
	var segs []Segment
	for len(p.buf) > 0 {
		if p.inThought {
			if idx := strings.Index(p.buf, thoughtCloseTag); idx >= 0 {
				if idx > 0 {
					segs = appendSegment(segs, Thought, p.buf[:idx])
				}
				p.buf = p.buf[idx+len(thoughtCloseTag):]
				p.inThought = false
				continue
			}
			keep := partialTagSuffix(p.buf, thoughtCloseTag)
			if emit := len(p.buf) - keep; emit > 0 {
				segs = appendSegment(segs, Thought, p.buf[:emit])
				p.buf = p.buf[emit:]
			}
			break
		}
		if idx := strings.Index(p.buf, thoughtOpenTag); idx >= 0 {
			if idx > 0 {
				segs = appendSegment(segs, Visible, p.buf[:idx])
			}
			p.buf = p.buf[idx+len(thoughtOpenTag):]
			p.inThought = true
			continue
		}
		keep := partialTagSuffix(p.buf, thoughtOpenTag)
		if emit := len(p.buf) - keep; emit > 0 {
			segs = appendSegment(segs, Visible, p.buf[:emit])
			p.buf = p.buf[emit:]
		}
		break
	}
	return segs
}

func (p *Parser) Flush() []Segment {
	if p.buf == "" {
		return nil
	}
	kind := Visible
	if p.inThought {
		kind = Thought
	}
	seg := Segment{Kind: kind, Text: p.buf}
	p.buf = ""
	return []Segment{seg}
}

// StripThoughts returns content with inline <thought>...</thought> sections
// removed, including unclosed trailing thought blocks.
func StripThoughts(content string) string {
	if content == "" {
		return ""
	}
	p := &Parser{}
	segs := append(p.Feed(content), p.Flush()...)
	var b strings.Builder
	for _, seg := range segs {
		if seg.Kind == Visible {
			b.WriteString(seg.Text)
		}
	}
	return b.String()
}

func partialTagSuffix(s, tag string) int {
	maxLen := min(len(s), len(tag)-1)
	for n := maxLen; n > 0; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}

func appendSegment(segs []Segment, kind SegmentKind, text string) []Segment {
	if text == "" {
		return segs
	}
	if n := len(segs); n > 0 && segs[n-1].Kind == kind {
		segs[n-1].Text += text
		return segs
	}
	return append(segs, Segment{Kind: kind, Text: text})
}
