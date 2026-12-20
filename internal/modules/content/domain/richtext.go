package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 富文本安全边界：只接收 TipTap JSON 文档，不接收裸 HTML。
// 节点/标记/属性白名单校验后由本文件用标准库转义渲染安全 HTML。
const (
	MaxRichDocBytes = 256 * 1024
	MaxRichNodes    = 10000
	MaxRichDepth    = 32
	maxURLRunes     = 1024
	maxAltRunes     = 300
)

var (
	ErrRichDocInvalid = errors.New("content: rich text document invalid")
	codeLangRE        = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,32}$`)
)

type richNode struct {
	Type    string         `json:"type"`
	Content []richNode     `json:"content,omitempty"`
	Text    string         `json:"text,omitempty"`
	Marks   []richMark     `json:"marks,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
}

type richMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type richRenderer struct {
	nodes int
	html  strings.Builder
	plain strings.Builder
}

// NormalizeRichDoc 解析+白名单校验 TipTap JSON，返回规范化 JSON、安全 HTML 与纯文本摘要源。
func NormalizeRichDoc(raw string) (docJSON, safeHTML, plainText string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return `{"type":"doc","content":[]}`, "", "", nil
	}
	if len(raw) > MaxRichDocBytes {
		return "", "", "", fmt.Errorf("%w: document too large", ErrRichDocInvalid)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var root richNode
	if err := dec.Decode(&root); err != nil {
		return "", "", "", fmt.Errorf("%w: %v", ErrRichDocInvalid, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return "", "", "", fmt.Errorf("%w: trailing data", ErrRichDocInvalid)
	}
	if root.Type != "doc" || len(root.Marks) > 0 || root.Attrs != nil || root.Text != "" {
		return "", "", "", fmt.Errorf("%w: root must be doc", ErrRichDocInvalid)
	}
	for i := range root.Content {
		switch root.Content[i].Type {
		case "paragraph", "heading", "bulletList", "orderedList", "blockquote", "codeBlock", "horizontalRule", "image":
		default:
			return "", "", "", fmt.Errorf("%w: unsupported block node %q", ErrRichDocInvalid, root.Content[i].Type)
		}
	}
	r := &richRenderer{}
	if err := r.renderChildren(root.Content, 0); err != nil {
		return "", "", "", err
	}
	b, _ := json.Marshal(root)
	plain := strings.Join(strings.Fields(r.plain.String()), " ")
	return string(b), r.html.String(), plain, nil
}

// PlainTextOfDoc 从已校验文档提取纯文本（解析失败返回空）。
func PlainTextOfDoc(docJSON string) string {
	raw := strings.TrimSpace(docJSON)
	if raw == "" {
		return ""
	}
	var root richNode
	if err := json.Unmarshal([]byte(raw), &root); err != nil || root.Type != "doc" {
		return ""
	}
	r := &richRenderer{}
	if err := r.renderChildren(root.Content, 0); err != nil {
		return ""
	}
	return strings.Join(strings.Fields(r.plain.String()), " ")
}

func (r *richRenderer) renderChildren(children []richNode, depth int) error {
	if depth > MaxRichDepth {
		return fmt.Errorf("%w: max depth exceeded", ErrRichDocInvalid)
	}
	for i := range children {
		if err := r.renderNode(&children[i], depth); err != nil {
			return err
		}
	}
	return nil
}

func (r *richRenderer) renderNode(n *richNode, depth int) error {
	r.nodes++
	if r.nodes > MaxRichNodes {
		return fmt.Errorf("%w: too many nodes", ErrRichDocInvalid)
	}
	switch n.Type {
	case "paragraph":
		if err := allowAttrs(n.Attrs, "textAlign"); err != nil {
			return err
		}
		style, err := alignmentStyle(n.Attrs)
		if err != nil {
			return err
		}
		r.html.WriteString("<p")
		if style != "" {
			r.html.WriteString(` style="text-align:` + style + `"`)
		}
		r.html.WriteByte('>')
		if err := r.inlineChildren(n, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</p>\n")
	case "heading":
		if err := allowAttrs(n.Attrs, "level", "textAlign"); err != nil {
			return err
		}
		level, err := intAttr(n.Attrs, "level")
		if err != nil || (level != 2 && level != 3) {
			return fmt.Errorf("%w: heading level must be 2 or 3", ErrRichDocInvalid)
		}
		style, err := alignmentStyle(n.Attrs)
		if err != nil {
			return err
		}
		tag := "h" + strconv.Itoa(level)
		r.html.WriteString("<" + tag)
		if style != "" {
			r.html.WriteString(` style="text-align:` + style + `"`)
		}
		r.html.WriteByte('>')
		if err := r.inlineChildren(n, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</" + tag + ">\n")
	case "bulletList":
		if err := noAttrs(n.Attrs); err != nil {
			return err
		}
		r.html.WriteString("<ul>\n")
		if err := r.listItems(n, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</ul>\n")
	case "orderedList":
		if err := allowAttrs(n.Attrs, "start", "type"); err != nil {
			return err
		}
		r.html.WriteString("<ol")
		if n.Attrs != nil {
			if v, ok := n.Attrs["start"]; ok && v != nil {
				start, err := intValue(v)
				if err != nil || start < 1 || start > 1000000 {
					return fmt.Errorf("%w: orderedList start invalid", ErrRichDocInvalid)
				}
				r.html.WriteString(` start="` + strconv.Itoa(start) + `"`)
			}
			if v, ok := n.Attrs["type"]; ok && v != nil {
				s, ok := v.(string)
				if !ok || !strings.Contains("1aAiI", s) || len(s) != 1 {
					return fmt.Errorf("%w: orderedList type invalid", ErrRichDocInvalid)
				}
			}
		}
		r.html.WriteString(">\n")
		if err := r.listItems(n, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</ol>\n")
	case "blockquote":
		if err := noAttrs(n.Attrs); err != nil {
			return err
		}
		r.html.WriteString("<blockquote>\n")
		if err := r.renderChildren(n.Content, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</blockquote>\n")
	case "codeBlock":
		if err := allowAttrs(n.Attrs, "language"); err != nil {
			return err
		}
		lang := ""
		if n.Attrs != nil {
			if v, ok := n.Attrs["language"]; ok && v != nil {
				s, ok := v.(string)
				if !ok || (s != "" && !codeLangRE.MatchString(s)) {
					return fmt.Errorf("%w: code language invalid", ErrRichDocInvalid)
				}
				lang = s
			}
		}
		r.html.WriteString("<pre><code")
		if lang != "" {
			r.html.WriteString(` class="language-` + lang + `"`)
		}
		r.html.WriteByte('>')
		for i := range n.Content {
			c := &n.Content[i]
			if c.Type != "text" || len(c.Marks) > 0 || c.Attrs != nil {
				return fmt.Errorf("%w: codeBlock only accepts plain text", ErrRichDocInvalid)
			}
			r.nodes++
			r.appendText(c.Text)
		}
		r.html.WriteString("</code></pre>\n")
	case "horizontalRule":
		if err := noAttrs(n.Attrs); err != nil {
			return err
		}
		r.html.WriteString("<hr>\n")
	case "text":
		if err := r.renderText(n); err != nil {
			return err
		}
	case "hardBreak":
		if len(n.Content) > 0 || n.Text != "" || len(n.Marks) > 0 {
			return fmt.Errorf("%w: hardBreak invalid", ErrRichDocInvalid)
		}
		r.html.WriteString("<br>\n")
	case "image":
		return r.renderImage(n)
	default:
		return fmt.Errorf("%w: unsupported node %q", ErrRichDocInvalid, n.Type)
	}
	return nil
}

func (r *richRenderer) inlineChildren(n *richNode, depth int) error {
	if depth > MaxRichDepth {
		return fmt.Errorf("%w: max depth exceeded", ErrRichDocInvalid)
	}
	for i := range n.Content {
		c := &n.Content[i]
		if c.Type != "text" && c.Type != "hardBreak" && c.Type != "image" {
			return fmt.Errorf("%w: unsupported inline node %q", ErrRichDocInvalid, c.Type)
		}
		if err := r.renderNode(c, depth); err != nil {
			return err
		}
	}
	return nil
}

func (r *richRenderer) listItems(n *richNode, depth int) error {
	for i := range n.Content {
		item := &n.Content[i]
		if item.Type != "listItem" {
			return fmt.Errorf("%w: list only accepts listItem", ErrRichDocInvalid)
		}
		if err := noAttrs(item.Attrs); err != nil {
			return err
		}
		r.nodes++
		if r.nodes > MaxRichNodes {
			return fmt.Errorf("%w: too many nodes", ErrRichDocInvalid)
		}
		r.html.WriteString("<li>")
		if err := r.renderChildren(item.Content, depth+1); err != nil {
			return err
		}
		r.html.WriteString("</li>\n")
	}
	return nil
}

func (r *richRenderer) renderText(n *richNode) error {
	if len(n.Content) > 0 || n.Attrs != nil {
		return fmt.Errorf("%w: text node invalid", ErrRichDocInvalid)
	}
	inner := html.EscapeString(n.Text)
	for i := len(n.Marks) - 1; i >= 0; i-- {
		m := &n.Marks[i]
		switch m.Type {
		case "bold":
			if err := noAttrs(m.Attrs); err != nil {
				return err
			}
			inner = "<strong>" + inner + "</strong>"
		case "italic":
			if err := noAttrs(m.Attrs); err != nil {
				return err
			}
			inner = "<em>" + inner + "</em>"
		case "underline":
			if err := noAttrs(m.Attrs); err != nil {
				return err
			}
			inner = "<u>" + inner + "</u>"
		case "strike":
			if err := noAttrs(m.Attrs); err != nil {
				return err
			}
			inner = "<s>" + inner + "</s>"
		case "link":
			// TipTap Link 默认输出 target/rel/class/title（多為 null）；仅校验 href，
			// 其余属性忽略不渲染（渲染层固定输出安全 target/rel）。
			if err := allowAttrs(m.Attrs, "href", "target", "rel", "class", "title"); err != nil {
				return err
			}
			if err := carryAttrs(m.Attrs, "target", "rel", "class", "title"); err != nil {
				return err
			}
			href, err := stringAttr(m.Attrs, "href")
			if err != nil || !validLinkURL(href) {
				return fmt.Errorf("%w: link href invalid", ErrRichDocInvalid)
			}
			inner = `<a href="` + html.EscapeString(href) + `" target="_blank" rel="noopener noreferrer">` + inner + "</a>"
		case "textStyle":
			if err := allowAttrs(m.Attrs, "color"); err != nil {
				return err
			}
			color, err := stringAttr(m.Attrs, "color")
			if err != nil || !titleColorRE.MatchString(color) {
				return fmt.Errorf("%w: text color invalid", ErrRichDocInvalid)
			}
			inner = `<span style="color:` + strings.ToUpper(color) + `">` + inner + "</span>"
		default:
			return fmt.Errorf("%w: unsupported mark %q", ErrRichDocInvalid, m.Type)
		}
	}
	r.html.WriteString(inner)
	r.appendPlain(n.Text)
	return nil
}

func (r *richRenderer) renderImage(n *richNode) error {
	if len(n.Content) > 0 || n.Text != "" || len(n.Marks) > 0 {
		return fmt.Errorf("%w: image node invalid", ErrRichDocInvalid)
	}
	// TipTap Image 默认输出 width/height（通常为 null）；只使用 src/alt，其他忽略。
	if err := allowAttrs(n.Attrs, "src", "alt", "title", "width", "height"); err != nil {
		return err
	}
	if err := carryAttrs(n.Attrs, "width", "height"); err != nil {
		return err
	}
	src, err := stringAttr(n.Attrs, "src")
	if err != nil || len(src) > maxURLRunes || !validHTTPURL(src) {
		return fmt.Errorf("%w: image src invalid", ErrRichDocInvalid)
	}
	alt := ""
	if n.Attrs != nil {
		if v, ok := n.Attrs["alt"]; ok && v != nil {
			s, ok := v.(string)
			if !ok || utf8.RuneCountInString(s) > maxAltRunes {
				return fmt.Errorf("%w: image alt invalid", ErrRichDocInvalid)
			}
			alt = s
		}
		if v, ok := n.Attrs["title"]; ok && v != nil {
			s, ok := v.(string)
			if !ok || utf8.RuneCountInString(s) > maxAltRunes {
				return fmt.Errorf("%w: image title invalid", ErrRichDocInvalid)
			}
		}
	}
	r.html.WriteString(`<img src="` + html.EscapeString(src) + `" alt="` + html.EscapeString(alt) + `">`)
	return nil
}

func (r *richRenderer) appendText(s string) {
	if s == "" {
		return
	}
	r.html.WriteString(html.EscapeString(s))
	r.appendPlain(s)
}

func (r *richRenderer) appendPlain(s string) {
	if s == "" {
		return
	}
	r.plain.WriteString(s)
	r.plain.WriteByte(' ')
}

func hasControlChar(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

// carryAttrs 校验「允许携带但不渲染」的属性：只接受 nil、数字或限长字符串，
// 防止借这些属性名持久化任意 JSON。
func carryAttrs(attrs map[string]any, keys ...string) error {
	for _, k := range keys {
		v, ok := attrs[k]
		if !ok || v == nil {
			continue
		}
		switch x := v.(type) {
		case float64:
		case string:
			if utf8.RuneCountInString(x) > maxAltRunes {
				return fmt.Errorf("%w: attr %q too long", ErrRichDocInvalid, k)
			}
		default:
			return fmt.Errorf("%w: attr %q must be null, number or string", ErrRichDocInvalid, k)
		}
	}
	return nil
}

func validLinkURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxURLRunes {
		return false
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		// 浏览器会剥掉 URL 里的制表/换行再解析："/\t/evil.com" 实为协议相对外链；
		// 该分支不经 url.Parse（Parse 本身拒绝控制字符），这里显式拒绝。
		return !strings.Contains(raw, "\\") && !hasControlChar(raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != "" || u.Path != ""
	default:
		return false
	}
}

func noAttrs(attrs map[string]any) error {
	if len(attrs) > 0 {
		return fmt.Errorf("%w: unexpected attrs", ErrRichDocInvalid)
	}
	return nil
}

func allowAttrs(attrs map[string]any, allowed ...string) error {
	if len(attrs) == 0 {
		return nil
	}
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		set[a] = true
	}
	for k := range attrs {
		if !set[k] {
			return fmt.Errorf("%w: unexpected attr %q", ErrRichDocInvalid, k)
		}
	}
	return nil
}

func alignmentStyle(attrs map[string]any) (string, error) {
	if len(attrs) == 0 {
		return "", nil
	}
	v, ok := attrs["textAlign"]
	if !ok || v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok || (s != "left" && s != "center" && s != "right") {
		return "", fmt.Errorf("%w: textAlign invalid", ErrRichDocInvalid)
	}
	return s, nil
}

func intAttr(attrs map[string]any, key string) (int, error) {
	if attrs == nil {
		return 0, fmt.Errorf("%w: missing %s", ErrRichDocInvalid, key)
	}
	v, ok := attrs[key]
	if !ok {
		return 0, fmt.Errorf("%w: missing %s", ErrRichDocInvalid, key)
	}
	return intValue(v)
}

func intValue(v any) (int, error) {
	f, ok := v.(float64)
	if !ok || f != float64(int(f)) {
		return 0, fmt.Errorf("%w: not an integer", ErrRichDocInvalid)
	}
	return int(f), nil
}

func stringAttr(attrs map[string]any, key string) (string, error) {
	if attrs == nil {
		return "", fmt.Errorf("%w: missing %s", ErrRichDocInvalid, key)
	}
	v, ok := attrs[key]
	if !ok {
		return "", fmt.Errorf("%w: missing %s", ErrRichDocInvalid, key)
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s must be string", ErrRichDocInvalid, key)
	}
	return s, nil
}
