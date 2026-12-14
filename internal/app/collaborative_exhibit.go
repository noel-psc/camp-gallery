package app

import (
	"sweet-camp/internal/collaborative"
)

// The finale and overall progress are independent of the gallery filters.
type collaborativeExhibit struct {
	Published int
	Shown     []*collaborativeStationView
	Pending   []*collaborativeStationView
	Finale    *collaborativeStationView
}

func (p collaborativePage) Exhibit() collaborativeExhibit {
	var e collaborativeExhibit
	for i := range p.Stations {
		v := &p.Stations[i]
		if v.Station.IsFinale {
			e.Finale = v
			continue
		}
		if v.Group == nil {
			continue
		}
		if v.Published {
			e.Published++
		}
		if p.GroupFilter > 0 && v.Group.GroupNo != p.GroupFilter {
			continue
		}
		if p.StationFilter > 0 && v.Station.StationNo != p.StationFilter {
			continue
		}
		if !v.Published {
			e.Pending = append(e.Pending, v)
		} else if v.hasKind(p.KindFilter) {
			e.Shown = append(e.Shown, v)
		}
	}
	return e
}

func (v *collaborativeStationView) hasKind(kind string) bool {
	if kind == "" || kind == "note" && (len(v.Version.Items) == 0 || v.Version.ReflectionNote != "" || v.Version.ProcessNote != "") {
		return true
	}
	for i := range v.Version.Items {
		if v.Version.Items[i].Kind == kind {
			return true
		}
	}
	return false
}

func (v *collaborativeStationView) Highlight() string {
	ver := &v.Version
	for _, text := range []string{ver.Summary, ver.ReflectionNote, ver.ProcessNote} {
		if text != "" {
			return text
		}
	}
	for i := range ver.Items {
		item := &ver.Items[i]
		if item.Caption != "" {
			return item.Caption
		}
		if item.Body != "" {
			return item.Body
		}
	}
	if len(ver.Items) > 0 {
		return ver.Items[0].Title
	}
	return ""
}

// Questions refer only to facts in the original readings. A teacher may
// replace a station's story without keeping the original places or dates.
func (v collaborativeStationView) Question(camp collaborative.Campaign) string {
	if !camp.Historical {
		return ""
	}
	st := v.Station
	if st.StationNo > len(collaborative.DefaultStations) || st.Story != collaborative.DefaultStations[st.StationNo-1].Story || st.StationNo == 8 && !camp.MapEnabled {
		return "如果把这段故事讲给同学听，你最想讲哪件事？为什么？"
	}
	return [...]string{
		1:  "从何家冲出发的第二天，队伍经过了哪些地方？",
		2:  "寒潮和雨雪会给赶路的人带来哪些困难？",
		3:  "为什么到了庾家河，队伍过了半年多才继续向西走？",
		4:  "如果庄稼来不及收，当地人会遇到什么困难？",
		5:  "从静宁往哪个方向走，才会翻过六盘山？",
		6:  "到一个不熟悉的地方做客，怎样做才算尊重当地的风俗？",
		7:  "山洪让渡河的队伍遇到了什么困难？",
		8:  "看一看路线图，四坡村之后的箭头为什么折回了西边？",
		9:  "在今天的地图上找保安县，应该找哪个县名？",
		10: "队伍抵达永坪和三支队伍会师，是同一天吗？",
	}[st.StationNo]
}
