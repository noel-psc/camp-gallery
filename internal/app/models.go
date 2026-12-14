package app

import (
	"sweet-camp/internal/access"
	"sweet-camp/internal/individual"
	"sweet-camp/internal/project"
	"sweet-camp/internal/roster"
)

type Page struct {
	Projects *project.Index
	Session  *sessionDesk
	Preview  *roster.Preview

	SessionTask                               string
	StoryPrompts                              bool
	Exports                                   *exportsPage
	Operations                                *operationsPage
	Staff                                     *access.Identity
	CanManage                                 bool
	Team                                      *teamPage
	Title, ActiveNav, CSRF, Notice, Error     string
	Activity                                  individual.Activity
	Activities                                []individual.Activity
	Workbench                                 *workbenchPage
	Student                                   individual.Student
	Students                                  []individual.Student
	Works                                     []individual.Work
	Classes                                   []string
	ClassFilter, Search, FormClass, FormNames string
	Submission                                string
	Editing, Editable, IsAdmin                bool
	RequestID, FreeSpace, Next                string
	MaxUploadMB                               int64
	UploadTimeoutMS                           int64
}
