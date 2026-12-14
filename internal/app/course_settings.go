package app

import (
	"net/url"
	"strconv"

	"sweet-camp/internal/collaborative"
)

func readCourse(form url.Values, base collaborative.Course) (collaborative.Course, error) {
	c := collaborative.Course{Map: form.Get("map") == "1", NoFinale: form.Get("no_finale") == "1"}
	switch form.Get("course") {
	case "":
		return base, nil
	case "history":
		c.Historical = true
	case "groups", "custom":
		c.GroupsOnly = form.Get("course") == "groups"
		c.Groups, _ = strconv.Atoi(form.Get("groups"))
		if !c.GroupsOnly {
			c.Stations, _ = strconv.Atoi(form.Get("stations"))
		}
	default:
		return collaborative.Course{}, &uploadError{400, "请选择有效的课程模板"}
	}
	c = c.Normalized()
	if err := c.Validate(); err != nil {
		return c, &uploadError{400, err.Error()}
	}
	return c, nil
}
