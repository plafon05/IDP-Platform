package main

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestWorkbookUnicodeAndFormulaSafety(t *testing.T) {
	view := overview{Employees: []employeeRow{{Name: "=HYPERLINK(\"https://example.test\",\"Имя\")", Development: newSummary(), Adaptation: newSummary()}},
		Development: newSummary(), Adaptation: newSummary()}
	data, err := workbook(view, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if got, err := book.GetCellValue("Сотрудники", "A2"); err != nil || got != view.Employees[0].Name {
		t.Fatalf("incorrect cell: %q, %v", got, err)
	}
	if formula, err := book.GetCellFormula("Сотрудники", "A2"); err != nil || formula != "" {
		t.Fatalf("formula was inserted: %q, %v", formula, err)
	}
}

func TestPDFUnicodeFont(t *testing.T) {
	font := os.Getenv("STAGE8_TEST_FONT")
	if font == "" {
		t.Skip("set STAGE8_TEST_FONT to a Cyrillic TrueType font")
	}
	view := overview{Employees: []employeeRow{{Name: "Сотрудник Ёлкин", Development: newSummary(), Adaptation: newSummary()}},
		Development: newSummary(), Adaptation: newSummary()}
	ttf, err := os.ReadFile(font)
	if err != nil {
		t.Fatal(err)
	}
	file, err := pdfDocument(ttf, view, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(file, []byte("%PDF-")) || !bytes.Contains(file, []byte("/FontFile2")) || !bytes.Contains(file, []byte("/ToUnicode")) {
		t.Fatal("PDF lacks an embedded Unicode font")
	}
}
