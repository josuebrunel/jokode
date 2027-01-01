package main

import "strings"

type contentSegmentKind int

const (
	contentVisible contentSegmentKind = iota
	contentThought
)

type contentSegment struct {
	kind contentSegmentKind
	text string
}

// thoughtTagParser splits inline <thought>...</thought> sections out of
// streamed assistant content, holding back partial tags across chunks.
type thoughtTagParser struct {
	inThought bool
	buf       string
}

const (
	thoughtOpenTag  = "<thought>"
	thoughtCloseTag = "</thought>"
)

func (p *thoughtTagParser) feed(chunk string) []contentSegment {
	p.buf += chunk
	var segs []contentSegment
	for len(p.buf) > 0 {
		if p.inThought {
			if idx := strings.Index(p.buf, thoughtCloseTag); idx >= 0 {
				if idx > 0 {
					segs = appendSegment(segs, contentThought, p.buf[:idx])
				}
				p.buf = p.buf[idx+len(thoughtCloseTag):]
				p.inThought = false
				continue
			}
			keep := partialTagSuffix(p.buf, thoughtCloseTag)
			if emit := len(p.buf) - keep; emit > 0 {
				segs = appendSegment(segs, contentThought, p.buf[:emit])
				p.buf = p.buf[emit:]
			}
			break
		}
		if idx := strings.Index(p.buf, thoughtOpenTag); idx >= 0 {
			if idx > 0 {
				segs = appendSegment(segs, contentVisible, p.buf[:idx])
			}
			p.buf = p.buf[idx+len(thoughtOpenTag):]
			p.inThought = true
			continue
		}
		keep := partialTagSuffix(p.buf, thoughtOpenTag)
		if emit := len(p.buf) - keep; emit > 0 {
			segs = appendSegment(segs, contentVisible, p.buf[:emit])
			p.buf = p.buf[emit:]
		}
		break
	}
	return segs
}

func (p *thoughtTagParser) flush() []contentSegment {
	if p.buf == "" {
		return nil
	}
	kind := contentVisible
	if p.inThought {
		kind = contentThought
	}
	seg := contentSegment{kind: kind, text: p.buf}
	p.buf = ""
	return []contentSegment{seg}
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

func appendSegment(segs []contentSegment, kind contentSegmentKind, text string) []contentSegment {
	if text == "" {
		return segs
	}
	if n := len(segs); n > 0 && segs[n-1].kind == kind {
		segs[n-1].text += text
		return segs
	}
	return append(segs, contentSegment{kind: kind, text: text})
}
