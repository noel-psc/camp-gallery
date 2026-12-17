package app

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestMarchStationProgress(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	ctx := t.Context()
	group, err := collaborative.GetGroupByNo(ctx, s.app.db, camp.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	check := func(received, published, files int) {
		t.Helper()
		counts, err := s.app.liveCampaign(ctx, camp.ID)
		if err != nil || counts.GroupCount != 9 || counts.GroupSubmitted != received || counts.PendingGroups() != 9-received || counts.GroupPublished != published {
			t.Fatalf("unexpected group summary: %+v, %v", counts, err)
		}
		for _, st := range counts.Stations {
			if st.ID == group.StationID {
				if st.GroupAssets != files {
					t.Fatalf("Jingning received %d group works, want %d", st.GroupAssets, files)
				}
				return
			}
		}
		t.Fatal("missing Jingning progress")
	}
	check(0, 0, 0)
	s.post(t, "/admin/collaborative/upload?campaign=1&mode=camp", url.Values{"request_id": {identity.Token()}, "body": {"全营合影说明"}}, 303)
	check(0, 0, 0)
	for i := 1; i <= 2; i++ {
		s.post(t, "/admin/collaborative/upload?campaign=1&mode=group", url.Values{"request_id": {identity.Token()}, "group_id": {fmt.Sprint(group.ID)}, "body": {"静宁小组汇总"}}, 303)
		check(1, 0, i)
	}
	assets, err := collaborative.ListAssets(ctx, s.app.db, collaborative.AssetFilter{CampaignID: camp.ID, GroupID: group.ID})
	if err != nil || len(assets) != 2 {
		t.Fatal(err)
	}
	// A group submission cannot enter another group's draft even through a stale form.
	other, err := collaborative.GetGroupByNo(ctx, s.app.db, camp.ID, 6)
	if err != nil {
		t.Fatal(err)
	}
	item := fmt.Sprint(assets[0].ID)
	s.post(t, "/admin/collaborative/inbox/add-to-draft?campaign=1", url.Values{
		"asset_id": {item}, "station_id": {fmt.Sprint(other.StationID)},
	}, 409)
	for _, action := range []string{"save_draft", "publish"} {
		s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=1&station=%d", other.StationID), url.Values{
			"action": {action}, "draft_version": {"1"}, "draft_title": {"六盘山"}, "item_asset_id": {item},
		}, 409)
	}
	s.post(t, "/admin/collaborative/inbox/add-to-draft?campaign=1", url.Values{
		"asset_id": {item}, "station_id": {fmt.Sprint(camp.FinaleID)},
	}, 303)
	check(1, 0, 2)
	publish := fmt.Sprintf("/admin/collaborative/publish?campaign=1&station=%d", group.StationID)
	s.post(t, publish, url.Values{"action": {"publish"}, "draft_title": {"静宁小记"}, "draft_version": {"1"}, "item_asset_id": {fmt.Sprint(assets[0].ID)}}, 303)
	check(1, 1, 2)
	sh, err := collaborative.GetShowcaseByStation(ctx, s.app.db, camp.ID, group.StationID)
	if err != nil {
		t.Fatal(err)
	}
	s.post(t, publish, url.Values{"action": {"withdraw"}, "published_version_id": {fmt.Sprint(sh.PublishedVersionID)}}, 303)
	check(1, 0, 2)
	member := collaborativeSeedRoster(t, s, camp.ID, 5)[4]
	collaborativeInboxAsset(t, s, camp, member, "早期个人记录")
	check(1, 0, 2)
	for i, a := range assets {
		s.post(t, fmt.Sprintf("/admin/collaborative/assets/%d?campaign=1", a.ID), url.Values{"action": {"delete"}}, 303)
		check(1-i, 0, 1-i)
	}
	page := s.get(t, "/admin/collaborative/inbox?campaign=1", 200)
	if !strings.Contains(page, "早期个人记录") || strings.Contains(page, member.Token) || strings.Contains(page, "按学生筛选") {
		t.Fatal("lost an existing record or exposed personal submission controls")
	}
}

func TestMarchStationUpgrade(t *testing.T) {
	dir := t.TempDir()
	const custom = "周五带上纸桥，到教室集合。"
	var share string
	t.Run("previous", func(t *testing.T) {
		s := newTestSiteAt(t, dir)
		share = collaborativeDefaultCampaign(t, s.app).ShareToken
		if _, err := s.app.db.Exec(`UPDATE collaborative_sessions SET about_method=?,about_guide=? WHERE id=1`, custom, "学生与家长扫描个人码即可查看小组与站点、上传作品或回看下载（开放期结束后自动转为只读）；教师可通过“老师管理”登录后台完成名单导入、代传、草稿编辑、发布与投屏。"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.app.db.Exec(`INSERT INTO jobs(kind,scope,activity_id,teacher_id,state,created_at,updated_at,available_at) VALUES ('export','collaborative',1,0,'done',unixepoch(),unixepoch(),unixepoch()),('export','individual',1,0,'done',unixepoch(),unixepoch(),unixepoch()); PRAGMA user_version=16;`); err != nil {
			t.Fatal(err)
		}
	})
	s := newTestSiteAt(t, dir)
	camp := collaborativeDefaultCampaign(t, s.app)
	if camp.ShareToken != share || camp.AboutMethod != custom || !strings.Contains(camp.AboutGuide, "小组作品") {
		t.Fatal("unexpected course instructions or share link after upgrade")
	}
	var expired, kept bool
	if err := s.app.db.QueryRow(`SELECT (SELECT updated_at<=unixepoch()-86400 FROM jobs WHERE scope='collaborative' AND kind='export'),(SELECT updated_at>unixepoch()-86400 FROM jobs WHERE scope='individual' AND kind='export')`).Scan(&expired, &kept); err != nil || !expired || !kept {
		t.Fatal("incorrect export expiry", err)
	}
}
