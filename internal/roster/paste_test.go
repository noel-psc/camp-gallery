package roster

import "testing"

func TestPasteIndividual(t *testing.T) {
	for _, text := range []string{"\ufeff学号\t姓名\r\n001\tLi Ming\r\n", "001 Li Ming", "001，Li Ming"} {
		rows, err := ParseIndividual(text)
		if err != nil || len(rows) != 1 || rows[0].Number != "001" || rows[0].Name != "Li Ming" {
			t.Fatal(rows, err)
		}
	}
	for _, text := range []string{"学号\t姓名", "\t001\t小禾", "001\t\t小禾", "001\t小禾\t1", "001\t小禾\n001\t小星", "001\t\xff"} {
		if _, err := ParseIndividual(text); err == nil {
			t.Errorf("unexpected import %q", text)
		}
	}
}

func TestPasteGroups(t *testing.T) {
	rows, err := ParseGroups("\ufeff\r\n班级\t学号\t姓名\t小组号\r\n一班\t001\tLi Ming\t1\r\n一班\t\t小星\t2\n\t一班\t001\t小禾\t1\n一班\t002\t小星\t", 2)
	if err != nil || len(rows) != 4 || rows[0].StudentCode != "001" || rows[0].Name != "Li Ming" || rows[0].GroupNo != 1 {
		t.Fatal(rows, err)
	}
	for _, r := range rows[1:] {
		if r.Status != "error" {
			t.Fatal("shifted missing cell", r)
		}
	}
}
