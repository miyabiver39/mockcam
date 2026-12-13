package onvif

import (
	"bytes"
	"encoding/xml"
	"strconv"
	"strings"
)

// node is a namespace-agnostic XML element used to read SOAP requests. Every
// method is safe on a nil node, so optional elements need no checks.
type node struct {
	name  string
	attrs map[string]string
	text  string
	kids  []*node
}

// requestNode returns the operation element (first child of the SOAP Body).
func requestNode(envelope []byte) *node {
	dec := xml.NewDecoder(bytes.NewReader(envelope))
	root := &node{}
	stack := []*node{root}
	for len(stack) <= 32 { // bound the nesting of hostile documents
		t, err := dec.Token()
		if err != nil {
			break
		}
		switch e := t.(type) {
		case xml.StartElement:
			n := &node{name: e.Name.Local, attrs: map[string]string{}}
			for _, a := range e.Attr {
				n.attrs[a.Name.Local] = a.Value
			}
			parent := stack[len(stack)-1]
			parent.kids = append(parent.kids, n)
			stack = append(stack, n)
		case xml.CharData:
			stack[len(stack)-1].text += string(e)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	body := root.child("Envelope", "Body")
	if body == nil || len(body.kids) == 0 {
		return nil
	}
	return body.kids[0]
}

func (n *node) child(path ...string) *node {
	cur := n
	for _, name := range path {
		if cur == nil {
			return nil
		}
		var next *node
		for _, k := range cur.kids {
			if k.name == name {
				next = k
				break
			}
		}
		cur = next
	}
	return cur
}

func (n *node) all(name string) []*node {
	if n == nil {
		return nil
	}
	var out []*node
	for _, k := range n.kids {
		if k.name == name {
			out = append(out, k)
		}
	}
	return out
}

func (n *node) has(path ...string) bool { return n.child(path...) != nil }

func (n *node) str(path ...string) string {
	c := n.child(path...)
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.text)
}

func (n *node) attr(name string) string {
	if n == nil {
		return ""
	}
	return n.attrs[name]
}

func (n *node) boolean(path ...string) bool {
	v := n.str(path...)
	return v == "true" || v == "1"
}

func (n *node) num(path ...string) (float64, bool) {
	v, err := strconv.ParseFloat(n.str(path...), 64)
	return v, err == nil
}

func (n *node) strs(name string) []string {
	var out []string
	for _, k := range n.all(name) {
		out = append(out, strings.TrimSpace(k.text))
	}
	return out
}
