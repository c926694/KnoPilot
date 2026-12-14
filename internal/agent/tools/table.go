package tools

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"modernc.org/sqlite"

	"github.com/chenpeng/knopilot/internal/model"
)

type tableColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type dataset struct {
	columns []tableColumn
	rows    [][]string
}

func (t scopedTools) analyze(ctx context.Context, raw json.RawMessage) (*ToolResult, error) {
	var input struct {
		DocID  string `json:"doc_id"`
		Action string `json:"action"`
		SQL    string `json:"sql"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	if input.Action == "query" {
		input.SQL = strings.TrimSuffix(strings.TrimSpace(input.SQL), ";")
		if err := validateReadQuery(input.SQL); err != nil {
			return nil, err
		}
	}
	doc, err := t.document(ctx, input.DocID)
	if err != nil {
		return nil, err
	}
	ext := strings.TrimPrefix(strings.ToLower(doc.FileExt), ".")
	if ext != "csv" && ext != "xlsx" {
		return nil, errors.New("仅支持 CSV 或 XLSX 文档")
	}
	object, err := t.deps.Objects.Download(ctx, doc.StorageKey)
	if err != nil {
		return nil, err
	}
	defer object.Close()
	const fileLimit = 32 << 20
	content, err := io.ReadAll(io.LimitReader(object, fileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(content) > fileLimit {
		return nil, errors.New("文件超过 32 MiB")
	}
	table, err := readDataset(ctx, ext, content)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := table.load(ctx, db); err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.Raw(func(driverConn any) error {
		return driverConn.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(authorizeDataset)
	}); err != nil {
		return nil, err
	}

	statement, limit := input.SQL, 100
	if input.Action == "schema" {
		statement, limit = "SELECT * FROM dataset LIMIT 5", 5
	}
	queryContext, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	columns, rows, err := queryDataset(queryContext, conn, statement, limit)
	if err != nil {
		return nil, err
	}
	data := map[string]any{"table_name": "dataset", "columns": columns, "rows": rows}
	heading := fmt.Sprintf("SQL %s\n列名 %s\n查询结果 ", truncateTableText(statement, 160), truncateTableText(strings.Join(columns, ", "), 90))
	rowLimit := 4
	if input.Action == "schema" {
		data["columns"] = table.columns
		fields := make([]string, len(table.columns))
		for i, column := range table.columns {
			fields[i] = column.Name + " " + column.Type
		}
		heading = fmt.Sprintf("表名 dataset\n字段 %s\n样例 ", truncateTableText(strings.Join(fields, ", "), 160))
		rowLimit = 3
	}
	value, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	snippet, err := tableSnippet(heading, rows[:min(len(rows), rowLimit)])
	if err != nil {
		return nil, err
	}
	data["citations"] = []model.Citation{{Index: 1, KBID: doc.KBID, KBName: t.kbNames[doc.KBID],
		DocID: doc.ID, DocName: doc.Filename, Snippet: snippet, Score: 1}}
	return &ToolResult{Success: true, Output: fmt.Sprintf("[1] %s (table_name=dataset)\n%s", doc.Filename, value), Data: data}, nil
}

func tableSnippet(heading string, rows [][]any) (string, error) {
	if len(rows) == 0 {
		return heading + "[]", nil
	}
	const limit = 400
	const separator = "；"
	// 为每行预留字符，防止长文本占满后续样例的空间。
	rowBudget := (limit - utf8.RuneCountInString(heading) - (len(rows) - 1)) / len(rows)
	samples := make([]string, len(rows))
	for i, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			return "", err
		}
		samples[i] = truncateTableText(string(data), rowBudget)
	}
	return heading + strings.Join(samples, separator), nil
}

func truncateTableText(value string, limit int) string {
	if limit <= 1 {
		return ""
	}
	characters := []rune(value)
	if len(characters) <= limit {
		return value
	}
	return string(characters[:limit-1]) + "…"
}

var sqlQuotedValue = regexp.MustCompile("'(?:''|[^'])*'|\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|\\[[^\\]]*\\]")
var sqlWord = regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)

func validateReadQuery(statement string) error {
	const message = "只允许单条 SELECT 或 WITH ... SELECT 查询"
	statement = strings.TrimSuffix(strings.TrimSpace(statement), ";")
	unquoted := sqlQuotedValue.ReplaceAllString(statement, " ")
	if strings.ContainsAny(unquoted, ";'\x00\"`[]") || strings.Contains(unquoted, "--") ||
		strings.Contains(unquoted, "/*") || strings.Contains(unquoted, "*/") {
		return errors.New(message)
	}
	normalized := strings.ToUpper(strings.TrimSpace(unquoted))
	words := sqlWord.FindAllString(normalized, -1)
	if len(words) == 0 || !strings.HasPrefix(normalized, words[0]) || (words[0] != "SELECT" && words[0] != "WITH") {
		return errors.New(message)
	}
	selectFound := false
	for _, word := range words {
		if strings.HasPrefix(word, "PRAGMA_") {
			return errors.New(message)
		}
		switch word {
		case "SELECT":
			selectFound = true
		case "INSERT", "UPDATE", "DELETE", "DROP", "ALTER", "CREATE", "PRAGMA", "ATTACH", "DETACH",
			"VACUUM", "REPLACE", "REINDEX", "ANALYZE", "LOAD_EXTENSION", "BEGIN", "COMMIT", "ROLLBACK":
			return errors.New(message)
		}
	}
	if !selectFound {
		return errors.New(message)
	}
	return nil
}

func authorizeDataset(action sqlite.AuthorizerActionCode, first, second, database, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthRead:
		if database == "" || first == "dataset" && database == "main" {
			return sqlite.AuthorizerOK
		}
	case sqlite.AuthFunction:
		switch strings.ToLower(second) {
		case "load_extension", "readfile", "writefile", "edit", "fts3_tokenizer":
		default:
			return sqlite.AuthorizerOK
		}
	}
	return sqlite.AuthorizerDeny
}

func readDataset(ctx context.Context, ext string, content []byte) (dataset, error) {
	if ext == "csv" {
		reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))))
		reader.FieldsPerRecord = -1
		rows, err := reader.ReadAll()
		if err != nil {
			return dataset{}, err
		}
		return collectDataset(ctx, []worksheet{{rows: rows}}, false)
	}
	dir := filepath.Join(".scratch", "table-import")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return dataset{}, err
	}
	book, err := excelize.OpenReader(bytes.NewReader(content), excelize.Options{
		UnzipSizeLimit: 128 << 20, TmpDir: dir, RawCellValue: true,
	})
	if err != nil {
		return dataset{}, err
	}
	defer book.Close()
	names := book.GetSheetList()
	sheets := make([]worksheet, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return dataset{}, err
		}
		rows, err := book.GetRows(name)
		if err != nil {
			return dataset{}, err
		}
		sheets = append(sheets, worksheet{name: name, rows: rows})
	}
	return collectDataset(ctx, sheets, len(names) > 1)
}

type worksheet struct {
	name string
	rows [][]string
}

func collectDataset(ctx context.Context, sheets []worksheet, includeSheet bool) (dataset, error) {
	var output dataset
	columnIndex := make(map[string]int)
	if includeSheet {
		output.columns = append(output.columns, tableColumn{Name: "__sheet_name", Type: "TEXT"})
		columnIndex["__sheet_name"] = 0
	}
	for _, sheet := range sheets {
		if len(sheet.rows) == 0 {
			continue
		}
		width := 0
		for _, row := range sheet.rows {
			width = max(width, len(row))
		}
		seen := make(map[string]bool)
		order := make([]int, width)
		for i := range width {
			name := ""
			if i < len(sheet.rows[0]) {
				name = strings.TrimSpace(sheet.rows[0][i])
			}
			if name == "" {
				name = fmt.Sprintf("column_%d", i+1)
			}
			if includeSheet && strings.EqualFold(name, "__sheet_name") {
				name = "__sheet_name_value"
			}
			base := name
			for suffix := 2; seen[strings.ToLower(name)]; suffix++ {
				name = fmt.Sprintf("%s_%d", base, suffix)
			}
			key := strings.ToLower(name)
			seen[key] = true
			index, ok := columnIndex[key]
			if !ok {
				index = len(output.columns)
				columnIndex[key] = index
				output.columns = append(output.columns, tableColumn{Name: name})
			}
			order[i] = index
		}
		for _, row := range sheet.rows[1:] {
			if err := ctx.Err(); err != nil {
				return dataset{}, err
			}
			values := make([]string, len(output.columns))
			if includeSheet {
				values[0] = sheet.name
			}
			for i, value := range row {
				values[order[i]] = value
				column := &output.columns[order[i]]
				column.Type = inferColumn(column.Type, value)
			}
			output.rows = append(output.rows, values)
		}
	}
	if len(output.columns) == 0 || includeSheet && len(output.columns) == 1 {
		return dataset{}, errors.New("表格没有列")
	}
	for i := range output.columns {
		if output.columns[i].Type == "" {
			output.columns[i].Type = "TEXT"
		}
	}
	return output, nil
}

func inferColumn(current, value string) string {
	value = strings.TrimSpace(value)
	if current == "TEXT" || value == "" {
		return current
	}
	if _, err := strconv.ParseInt(value, 10, 64); err == nil {
		if current == "REAL" {
			return current
		}
		return "INTEGER"
	}
	if number, err := strconv.ParseFloat(value, 64); err == nil && !math.IsInf(number, 0) && !math.IsNaN(number) {
		return "REAL"
	}
	return "TEXT"
}

func (t dataset) load(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, "PRAGMA temp_store=MEMORY"); err != nil {
		return err
	}
	definitions := make([]string, len(t.columns))
	for i, column := range t.columns {
		if strings.ContainsRune(column.Name, 0) {
			return errors.New("列名包含无效字符")
		}
		definitions[i] = `"` + strings.ReplaceAll(column.Name, `"`, `""`) + `" ` + column.Type
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE dataset ("+strings.Join(definitions, ",")+")"); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	values := strings.TrimSuffix(strings.Repeat("?,", len(t.columns)), ",")
	insert, err := tx.PrepareContext(ctx, "INSERT INTO dataset VALUES ("+values+")")
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, row := range t.rows {
		params := make([]any, len(t.columns))
		for i, value := range row {
			if strings.TrimSpace(value) == "" {
				continue
			}
			params[i] = value
		}
		if _, err := insert.ExecContext(ctx, params...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "PRAGMA query_only=ON")
	return err
}

func queryDataset(ctx context.Context, db *sql.Conn, query string, limit int) ([]string, [][]any, error) {
	result, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	defer result.Close()
	columns, err := result.Columns()
	if err != nil {
		return nil, nil, err
	}
	rows := make([][]any, 0, limit)
	for len(rows) < limit && result.Next() {
		row := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := result.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		rows = append(rows, row)
	}
	return columns, rows, result.Err()
}
