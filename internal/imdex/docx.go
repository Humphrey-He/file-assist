package imdex

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
)

// docxToMarkdown 从 .docx 里抽出正文，转成现有切块器能识别的 markdown。
//
// 只用标准库：docx 本质是 zip，正文在 word/document.xml。段落样式里的
// Heading1/2/3 映射成 #/##/###，这样复习卡的小节标题和 md 文档一致。
// 旧版二进制 .doc 不是 zip，这里不处理——库里也没有 .doc 文件。
func docxToMarkdown(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", err
	}
	var body io.ReadCloser
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			body, err = f.Open()
			break
		}
	}
	if body == nil {
		if err != nil {
			return "", err
		}
		return "", io.ErrUnexpectedEOF
	}
	defer body.Close()

	dec := xml.NewDecoder(body)
	var out strings.Builder
	var (
		inPara   bool
		style    string
		paraText strings.Builder
	)
	flush := func() {
		if !inPara {
			return
		}
		text := strings.TrimSpace(paraText.String())
		inPara = false
		style = ""
		paraText.Reset()
		if text == "" {
			return
		}
		switch {
		case strings.HasPrefix(style, "Heading1") || style == "标题 1":
			out.WriteString("\n\n# " + text + "\n\n")
		case strings.HasPrefix(style, "Heading2") || style == "标题 2":
			out.WriteString("\n\n## " + text + "\n\n")
		case strings.HasPrefix(style, "Heading3") || style == "标题 3":
			out.WriteString("\n\n### " + text + "\n\n")
		default:
			out.WriteString("\n\n" + text + "\n\n")
		}
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				flush()
				inPara = true
			case "pStyle":
				if inPara {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							style = a.Value
						}
					}
				}
			case "tab":
				if inPara {
					paraText.WriteByte('\t')
				}
			case "br":
				if inPara {
					paraText.WriteByte('\n')
				}
			}
		case xml.CharData:
			if inPara {
				paraText.Write(t)
			}
		case xml.EndElement:
			if t.Name.Local == "p" {
				flush()
			}
		}
	}
	flush()
	return strings.TrimSpace(out.String()), nil
}
