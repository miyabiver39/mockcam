package events

import (
	"errors"
	"regexp"
	"strings"
)

// Filter selects messages by topic expression and message content, as used by
// CreatePullPointSubscription, Subscribe and the metadata configuration.
type Filter struct {
	topics  []string
	content func(Message) bool
}

// ErrFilter is returned for expressions outside the supported dialects.
var ErrFilter = errors.New("unsupported filter expression")

// ParseFilter builds a filter from a topic expression (Concrete or ONVIF
// ConcreteSet dialect) and an ONVIF ItemFilter expression; both are optional.
func ParseFilter(topic, content string) (Filter, error) {
	var f Filter
	if topic = strings.TrimSpace(topic); topic != "" {
		for _, t := range strings.Split(topic, "|") {
			t = strings.TrimSpace(t)
			if t == "" {
				return Filter{}, ErrFilter
			}
			f.topics = append(f.topics, stripPrefixes(t))
		}
	}
	if content = strings.TrimSpace(content); content != "" {
		p := &parser{tokens: tokenPattern.FindAllString(content, -1)}
		if strings.Join(p.tokens, "") != strings.Join(tokenPattern.FindAllString(content, -1), "") ||
			strings.TrimSpace(tokenPattern.ReplaceAllString(content, "")) != "" {
			return Filter{}, ErrFilter
		}
		expr, err := p.or()
		if err != nil || p.pos != len(p.tokens) {
			return Filter{}, ErrFilter
		}
		f.content = expr
	}
	return f, nil
}

var prefixPattern = regexp.MustCompile(`(^|/)[A-Za-z0-9_\-]+:`)

func stripPrefixes(t string) string { return prefixPattern.ReplaceAllString(t, "$1") }

// Match reports whether m passes the filter.
func (f Filter) Match(m Message) bool {
	if len(f.topics) > 0 {
		topic := stripPrefixes(m.Topic)
		matched := false
		for _, t := range f.topics {
			if rest, sub := strings.CutSuffix(t, "//."); sub {
				matched = matched || topic == rest || strings.HasPrefix(topic, rest+"/")
			} else {
				matched = matched || topic == t
			}
		}
		if !matched {
			return false
		}
	}
	return f.content == nil || f.content(m)
}

var tokenPattern = regexp.MustCompile(`boolean\(|//(?:tt:)?(?:SimpleItem|ElementItem)|\[|\]|\(|\)|@Name|@Value|=|"[^"]*"|'[^']*'|and\b|or\b|not\b`)

type parser struct {
	tokens []string
	pos    int
}

type expr = func(Message) bool

func (p *parser) peek() string {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return ""
}

func (p *parser) accept(tok string) bool {
	if p.peek() == tok {
		p.pos++
		return true
	}
	return false
}

func (p *parser) or() (expr, error) {
	left, err := p.and()
	for err == nil && p.accept("or") {
		var right expr
		right, err = p.and()
		l := left
		left = func(m Message) bool { return l(m) || right(m) }
	}
	return left, err
}

func (p *parser) and() (expr, error) {
	left, err := p.unary()
	for err == nil && p.accept("and") {
		var right expr
		right, err = p.unary()
		l := left
		left = func(m Message) bool { return l(m) && right(m) }
	}
	return left, err
}

func (p *parser) unary() (expr, error) {
	switch {
	case p.accept("not"):
		e, err := p.unary()
		return func(m Message) bool { return !e(m) }, err
	case p.accept("boolean("), p.accept("("):
		e, err := p.or()
		if err == nil && !p.accept(")") {
			err = ErrFilter
		}
		return e, err
	case strings.HasPrefix(p.peek(), "//"):
		p.pos++
		if !p.accept("[") {
			return nil, ErrFilter
		}
		conds := map[string]string{}
		for {
			key := p.peek()
			if key != "@Name" && key != "@Value" {
				return nil, ErrFilter
			}
			p.pos++
			if !p.accept("=") || len(p.peek()) < 2 {
				return nil, ErrFilter
			}
			conds[key] = p.peek()[1 : len(p.peek())-1]
			p.pos++
			if !p.accept("and") {
				break
			}
		}
		if !p.accept("]") {
			return nil, ErrFilter
		}
		return func(m Message) bool {
			for _, list := range [][]Item{m.Source, m.Data} {
				for _, item := range list {
					name, hasName := conds["@Name"]
					value, hasValue := conds["@Value"]
					if (!hasName || item.Name == name) && (!hasValue || item.Value == value) {
						return true
					}
				}
			}
			return false
		}, nil
	default:
		return nil, ErrFilter
	}
}
