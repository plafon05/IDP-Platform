package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/xuri/excelize/v2"
)

func calendar(at *time.Time) string {
	if at == nil {
		return "Нет данных"
	}
	return at.UTC().Format("02.01.2006 15:04:05") + " UTC"
}

func ratio(s stageSummary) any {
	if s.Progress == nil {
		return "Не рассчитано"
	}
	return *s.Progress
}

func caption(value string) string {
	if value == "" {
		return "Все доступные"
	}
	return value
}

func reportSummary(v overview, at time.Time) [][]any {
	department, position, employee := caption(v.Filters.Department), caption(v.Filters.Position), caption(v.Filters.Employee)
	for _, person := range v.Employees {
		if v.Filters.Department != "" && person.DepartmentName != nil && *person.DepartmentName != "" {
			department = *person.DepartmentName + " (" + v.Filters.Department + ")"
		}
		if v.Filters.Position != "" && person.PositionName != nil && *person.PositionName != "" {
			position = *person.PositionName + " (" + v.Filters.Position + ")"
		}
		if person.ID == v.Filters.Employee {
			employee = person.Name + " (" + v.Filters.Employee + ")"
		}
	}
	return [][]any{
		{"Аналитика развития"},
		{"Сформирован", calendar(&at)},
		{"Актуализация проекции", calendar(v.Updated)},
		{"Срез на", calendar(&v.AsOf)},
		{"Начало периода", caption(v.Filters.From)},
		{"Конец периода", caption(v.Filters.To)},
		{"Подразделение", department},
		{"Должность", position},
		{"Сотрудник", employee},
		{"В доступной выборке", len(v.Employees)},
		{"Неизвестное подразделение или должность по истории", v.UnknownOrganization},
		{"Неизвестна версия требований", v.UnknownRequirements},
		{"Компетенции без Final", v.Unassessed},
		{"Дефициты компетенций", v.Gap},
		{"Включения в резерв по целевым профилям", v.Reserve},
		{"Взвешенное выполнение ИПР, %", ratio(v.Development)},
		{"Просроченные задания ИПР", v.Development.OverdueTasks},
		{"Просроченные этапы ИПР", v.Development.OverdueStages},
		{"Взвешенное выполнение адаптации, %", ratio(v.Adaptation)},
		{"Просроченные задания адаптации", v.Adaptation.OverdueTasks},
		{"Просроченные этапы адаптации", v.Adaptation.OverdueStages},
		{"Действующие / завершённые / отменённые ИПР", fmt.Sprintf("%d / %d / %d", v.Development.Plans["active"], v.Development.Plans["completed"], v.Development.Plans["cancelled"])},
		{"Действующие / завершённые / отменённые ПА", fmt.Sprintf("%d / %d / %d", v.Adaptation.Plans["active"], v.Adaptation.Plans["completed"], v.Adaptation.Plans["cancelled"])},
	}
}

func employeeTable(v overview) [][]any {
	rows := [][]any{{"Сотрудник", "ИПР активные", "ИПР завершённые", "Выполнение ИПР, %", "Просрочено заданий ИПР", "Просрочено этапов ИПР",
		"ПА активные", "ПА завершённые", "Выполнение ПА, %", "Просрочено заданий ПА", "Просрочено этапов ПА", "Дефициты", "Без Final", "Резерв", "Версия требований", "Версия карьерной цели"}}
	for _, p := range v.Employees {
		var profile, goal any = "Нет данных", "Нет данных"
		var gap, unassessed any = "Нет данных", "Нет данных"
		if p.ProfileVersion != nil {
			profile = *p.ProfileVersion
			gap, unassessed = p.Gap, p.Unassessed
		}
		if p.GoalVersion != nil {
			goal = *p.GoalVersion
		}
		rows = append(rows, []any{p.Name, p.Development.Plans["active"], p.Development.Plans["completed"], ratio(p.Development),
			p.Development.OverdueTasks, p.Development.OverdueStages, p.Adaptation.Plans["active"], p.Adaptation.Plans["completed"], ratio(p.Adaptation),
			p.Adaptation.OverdueTasks, p.Adaptation.OverdueStages, gap, unassessed, p.Reserve, profile, goal})
	}
	return rows
}

func historyTable(v overview) [][]any {
	rows := [][]any{{"Сотрудник", "Время", "Событие", "Версия записи", "Профиль", "Версия требований", "Компетенция", "Значение"}}
	labels := map[string]string{levelKind: "Окончательная оценка", reserveKind: "Решение по кадровому резерву", goalKind: "Карьерная цель"}
	people := make(map[string]string, len(v.Employees))
	for _, p := range v.Employees {
		people[p.ID] = p.Name
	}
	for _, entry := range v.History {
		var p signalPayload
		_ = json.Unmarshal(entry.Payload, &p)
		var result any = "—"
		switch entry.Kind {
		case levelKind:
			if p.Level != nil {
				result = *p.Level
			}
		case reserveKind:
			if p.Included != nil && *p.Included {
				result = "Включён"
			} else {
				result = "Исключён"
			}
		}
		version := p.ProfileVersion
		if version == 0 {
			version = p.Version
		}
		rows = append(rows, []any{people[entry.Employee], calendar(&entry.At), labels[entry.Kind], entry.Version, p.Profile, version, p.Competency, result})
	}
	if v.HistoryTruncated {
		rows = append(rows, []any{"Показано 500 последних фактов. Для детализации сократите период или выберите сотрудника."})
	}
	return rows
}

func renderReport(format string, font []byte, v overview, at time.Time) ([]byte, error) {
	if format == "xlsx" {
		return workbook(v, at)
	}
	return pdfDocument(font, v, at)
}

func workbook(v overview, at time.Time) ([]byte, error) {
	file := excelize.NewFile()
	defer file.Close()
	sheets := []struct {
		name string
		rows [][]any
	}{
		{"Сводка", reportSummary(v, at)},
		{"Сотрудники", employeeTable(v)},
		{"История", historyTable(v)},
	}
	for i, sheet := range sheets {
		if i == 0 {
			if err := file.SetSheetName("Sheet1", sheet.name); err != nil {
				return nil, err
			}
		} else if _, err := file.NewSheet(sheet.name); err != nil {
			return nil, err
		}
		for index, row := range sheet.rows {
			cell := fmt.Sprintf("A%d", index+1)
			// SetSheetRow writes strings as cells, including values starting with '='.
			if err := file.SetSheetRow(sheet.name, cell, &row); err != nil {
				return nil, err
			}
		}
		if err := file.SetColWidth(sheet.name, "A", "A", 44); err != nil {
			return nil, err
		}
		if err := file.SetColWidth(sheet.name, "B", "P", 26); err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	if err := file.Write(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func pdfDocument(font []byte, v overview, at time.Time) ([]byte, error) {
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetTitle("Аналитика развития", true)
	pdf.SetMargins(12, 13, 12)
	pdf.SetAutoPageBreak(true, 14)
	pdf.AddUTF8FontFromBytes("cyrillic", "", font)
	pdf.SetFont("cyrillic", "", 10)
	pdf.AddPage()
	for _, line := range reportSummary(v, at) {
		pdf.MultiCell(0, 5, pdfLine(line), "", "L", false)
	}
	pdf.Ln(4)
	pdf.CellFormat(0, 7, "Сотрудники", "", 1, "L", false, 0, "")
	for _, p := range v.Employees {
		pdf.MultiCell(0, 5, fmt.Sprintf("%s · ИПР %d / %d · ПА %d / %d · дефициты %d · без Final %d · резерв %d",
			p.Name, p.Development.Plans["active"], p.Development.Plans["completed"], p.Adaptation.Plans["active"],
			p.Adaptation.Plans["completed"], p.Gap, p.Unassessed, p.Reserve), "", "L", false)
	}
	if len(v.History) > 0 {
		pdf.AddPage()
		pdf.CellFormat(0, 7, "История решений и оценок", "", 1, "L", false, 0, "")
		for _, line := range historyTable(v)[1:] {
			pdf.MultiCell(0, 5, pdfLine(line), "", "L", false)
		}
	}
	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func pdfLine(row []any) string {
	text := make([]string, len(row))
	for i, v := range row {
		if n, ok := v.(float64); ok {
			text[i] = fmt.Sprintf("%.2f", n)
		} else {
			text[i] = fmt.Sprint(v)
		}
	}
	return strings.Join(text, " · ")
}
