package parser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/xuri/excelize/v2"
)

func parseCSV(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(content, []byte("\uFEFF"))))
	reader.FieldsPerRecord = -1
	var rows [][]string
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ParsedDocument{}, err
		}
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		rows = append(rows, row)
	}
	var b sectionBuilder
	b.add("", 1, tableText(rows))
	return b.finish(filename, 1)
}

func parseExcel(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	// Excelize 可能为共享字符串和大工作表创建临时文件。
	const workbookLimit = 128 << 20
	workDir := filepath.Join(".scratch", "excelize")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return ParsedDocument{}, err
	}
	book, err := excelize.OpenReader(bytes.NewReader(content), excelize.Options{
		UnzipSizeLimit: workbookLimit, TmpDir: workDir,
	})
	if err != nil {
		return ParsedDocument{}, err
	}
	defer book.Close()
	var b sectionBuilder
	sheets := book.GetSheetList()
	for i, sheet := range sheets {
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		rows, err := book.GetRows(sheet)
		if err != nil {
			return ParsedDocument{}, err
		}
		b.add(sheet, i+1, tableText(rows))
	}
	return b.finish(filename, len(sheets))
}

func tableText(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var result strings.Builder
	result.WriteString(strings.Join(rows[0], " | "))
	for _, row := range rows[1:] {
		var cells []string
		for i, cell := range row {
			if cell == "" {
				continue
			}
			if i < len(rows[0]) && rows[0][i] != "" {
				cell = rows[0][i] + ": " + cell
			}
			cells = append(cells, cell)
		}
		if len(cells) > 0 {
			result.WriteByte('\n')
			result.WriteString(strings.Join(cells, " | "))
		}
	}
	return result.String()
}

func parseDOCX(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return ParsedDocument{}, err
	}
	file, err := archive.Open("word/document.xml")
	if err != nil {
		return ParsedDocument{}, err
	}
	defer file.Close()
	decoder := xml.NewDecoder(file)
	var b sectionBuilder
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ParsedDocument{}, err
		}
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "p" {
			continue
		}
		text, style, err := officeParagraph(decoder, element)
		if err != nil {
			return ParsedDocument{}, err
		}
		if level := officeHeadingLevel(style); level > 0 {
			b.heading(level, strings.TrimSpace(text), 1)
		} else {
			b.paragraph(text)
		}
	}
	b.flush(1)
	return b.finish(filename, 1)
}

func officeParagraph(decoder *xml.Decoder, paragraph xml.StartElement) (string, string, error) {
	var text strings.Builder
	var style string
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", "", err
		}
		switch element := token.(type) {
		case xml.StartElement:
			switch element.Name.Local {
			case "pStyle":
				for _, attr := range element.Attr {
					if attr.Name.Local == "val" {
						style = attr.Value
					}
				}
			case "t":
				var value string
				if err := decoder.DecodeElement(&value, &element); err != nil {
					return "", "", err
				}
				text.WriteString(value)
			case "br", "cr":
				text.WriteByte('\n')
			case "tab":
				text.WriteByte('\t')
			}
		case xml.EndElement:
			if element.Name == paragraph.Name {
				return text.String(), style, nil
			}
		}
	}
}
