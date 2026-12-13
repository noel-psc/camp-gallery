package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestHLExhibitProgressAndFilters(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := hlDefaultCampaign(t, s.app)
	share := "/c/" + camp.ShareToken
	works := share + "/works"
	for _, path := range []string{works, share + "/station/10", share + "/present?station=10"} {
		page := s.get(t, path, 200)
		if !strings.Contains(page, "全营成果正在整理") || strings.Contains(page, "本组") || strings.Contains(page, "第10组") {
			t.Errorf("%s: incorrect unpublished finale", path)
		}
	}
	page := s.get(t, works, 200)
	if !strings.Contains(page, "站点故事") || strings.Contains(page, "查看完整成果") {
		t.Error("no published groups: direct readers to station stories")
	}
	ctx := context.Background()
	publish := func(no int) {
		t.Helper()
		st, err := getHLStationByNo(ctx, s.app.db, camp.ID, no)
		if err != nil {
			t.Fatal(err)
		}
		sh, err := getHLShowcaseByStation(ctx, s.app.db, camp.ID, st.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.post(t, fmt.Sprintf("/admin/hl/publish?campaign=%d&station=%d", camp.ID, st.ID), url.Values{
			"showcase_id":      {fmt.Sprint(sh.ID)},
			"draft_version":    {fmt.Sprint(sh.DraftVersion)},
			"draft_title":      {st.Name + "小记"},
			"draft_reflection": {st.Name + "创作心得"},
			"action":           {"publish"},
		}, 303)
	}
	publish(5)
	publish(6)
	page = s.get(t, works, 200)
	if strings.Count(page, "查看完整成果") != 2 || !strings.Contains(page, "正在整理的 7 个小组") ||
		!strings.Contains(page, "静宁创作心得") || strings.Index(page, "静宁小记") >= strings.Index(page, "六盘山小记") {
		t.Error("missing highlights, progress or historical order")
	}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"group=6&station=6&kind=note", true},
		{"group=6&station=5", false},
		{"station=6&kind=image", false},
		{"group=6&kind=video", false},
		{"station=6&kind=doc", false},
	} {
		page := s.get(t, works+"?"+tc.query, 200)
		if strings.Contains(page, "静宁小记") != tc.want || strings.Contains(page, "六盘山小记") {
			t.Errorf("incorrect results for %q", tc.query)
		}
	}
	for _, no := range []int{1, 2, 3, 4, 7, 8, 9, 10} {
		publish(no)
	}
	page = s.get(t, works, 200)
	if strings.Count(page, "查看完整成果") != 9 || strings.Contains(page, "正在整理") || !strings.Contains(page, "全营成果：永坪小记") {
		t.Error("completed gallery should separate the finale and omit the progress list")
	}
}
