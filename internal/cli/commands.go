package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"sweet-camp/internal/project"
	"sweet-camp/internal/roster"
)

const usage = `camp：不带参数启动网站。在线管理在子命令后加 --site 站点根地址 --user 账号，密码从系统密钥环读取。
  camp project list
  camp project create --title 名称 [--kind individual|collaborative] [--task 任务]
  camp session create --session 项目号:新期号 --school 学校 --date YYYY-MM-DD --deadline YYYY-MM-DDTHH:MM [--kind 方式] [--groups 组数] [--title 名称] [--task 任务]
  camp students import --session 项目号:期号 [--class 班级] < 名单.txt
  camp teachers assign --session 项目号:期号 --teacher 账号 --role owner|assistant
  camp qr export --session 项目号:期号 [--class 班级] --out 二维码.zip
  camp works export --session 项目号:期号 --out 作品.zip
  camp session archive|restore --session 项目号:期号
写操作默认仅预览，追加 --apply 才提交。时间为北京时间。个人名单需 --class 和学号、姓名两列，小组名单粘贴班级、学号、姓名、小组号四列。`

type options struct {
	command, session, title, kind, task, school, date, deadline, class, teacher, role, output string
	site, user                                                                                string
	groups                                                                                    int
	apply, taskSet                                                                            bool
}

func (o *options) parse(args []string, out io.Writer) error {
	if len(args) < 2 {
		return errors.New(usage)
	}
	o.command = strings.Join(args[:2], " ")
	fs := flag.NewFlagSet(o.command, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.site, "site", "", "站点根地址")
	fs.StringVar(&o.user, "user", "", "教师或管理员账号")
	if args[0] != "project" {
		fs.StringVar(&o.session, "session", "", "项目号:期号")
	}
	switch o.command {
	case "project list":
	case "project create", "session create":
		fs.StringVar(&o.title, "title", "", "名称")
		fs.StringVar(&o.kind, "kind", "", "individual 或 collaborative")
		fs.StringVar(&o.task, "task", "", "学生任务")
		if o.command == "session create" {
			fs.StringVar(&o.school, "school", "", "学校")
			fs.StringVar(&o.date, "date", "", "举办日期 YYYY-MM-DD")
			fs.StringVar(&o.deadline, "deadline", "", "截止时间 YYYY-MM-DDTHH:MM")
			fs.IntVar(&o.groups, "groups", 0, "纯小组课堂的组数（1–30）")
		}
	case "students import":
		fs.StringVar(&o.class, "class", "", "个人创作班级")
	case "teachers assign":
		fs.StringVar(&o.teacher, "teacher", "", "教师登录账号")
		fs.StringVar(&o.role, "role", "", "owner（替换本期负责人）或 assistant（添加助教）")
	case "session archive", "session restore":
	case "qr export", "works export":
		fs.StringVar(&o.output, "out", "", "ZIP 文件路径，不覆盖已有文件")
		if o.command == "qr export" {
			fs.StringVar(&o.class, "class", "", "仅导出指定班级")
		}
	default:
		return errors.New(usage)
	}
	if args[1] != "list" && args[1] != "export" {
		fs.BoolVar(&o.apply, "apply", false, "确认写入")
	}
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("不接受额外参数：%s", fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "task" {
			o.taskSet = true
		}
	})
	if o.kind != "" && o.kind != "individual" && o.kind != "collaborative" {
		return errors.New("--kind 只接受 individual 或 collaborative")
	}
	if args[1] == "export" && o.output == "" {
		return errors.New("请用 --out 指定 ZIP 路径")
	}
	if args[0] != "project" && o.session == "" {
		return errors.New("请用 --session 指定项目号:期号")
	}
	return nil
}

// Run is the online management entry point. It never opens a second SQLite writer.
func Run(ctx context.Context, args []string, in io.Reader, out io.Writer, lookup func(context.Context, string, string) (string, error)) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	var o options
	if err := o.parse(args, out); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	c, err := login(ctx, o.site, o.user, lookup)
	if err != nil {
		return err
	}
	defer c.http.CloseIdleConnections()
	if o.command == "project create" {
		if strings.TrimSpace(o.title) == "" {
			return errors.New("请填写 --title")
		}
		if o.kind == "" {
			o.kind = "individual"
		}
		fmt.Fprintf(out, "新项目 %s · %s\n", o.title, o.kind)
		return o.change(ctx, c, out, "/admin/projects", url.Values{"action": {"project"}, "title": {o.title}, "kind": {o.kind}, "task": {o.task}})
	}
	var projects []project.Project
	path := "/admin/projects"
	var number int64
	if o.command != "project list" {
		p, n, _ := strings.Cut(o.session, ":")
		id, e := strconv.ParseInt(p, 10, 64)
		number, err = strconv.ParseInt(n, 10, 64)
		if e != nil || err != nil || id < 1 || number < 1 {
			return errors.New("期次格式为 项目号:期号，如 3:2")
		}
		path += fmt.Sprintf("/%d", id)
	}
	if err := c.json(ctx, path, nil, &projects); err != nil {
		return err
	}
	if o.command == "project list" {
		for _, p := range projects {
			fmt.Fprintf(out, "项目 %d\t%s\t%s\n", p.ID, p.Title, p.Kind)
			for _, s := range p.Sessions {
				state := ""
				if s.Archived {
					state = " 已归档"
				}
				fmt.Fprintf(out, "  %d:%d\t%s\t%s\t%s\t%s\t%d 人 %d 件%s\n", p.ID, s.Number, s.Kind, s.Title, s.School, s.HeldOn, s.Students, s.Works, state)
			}
		}
		return nil
	}
	if len(projects) != 1 {
		return errors.New("没有找到指定项目")
	}
	p := projects[0]
	if o.command == "session create" {
		if number != p.Next() {
			return fmt.Errorf("请核对期号，下一期为 %d:%d", p.ID, p.Next())
		}
		if o.school == "" || o.date == "" || o.deadline == "" {
			return errors.New("开期需指定 --school、--date 和 --deadline")
		}
		if o.kind == "" {
			o.kind = p.Kind
		}
		form := url.Values{"action": {"session"}, "number": {fmt.Sprint(number)}, "kind": {o.kind}, "school": {o.school}, "held_on": {o.date}, "deadline": {o.deadline}, "title": {o.title}}
		if o.taskSet {
			form.Set("task", o.task)
		}
		if o.groups != 0 {
			if o.kind != "collaborative" || o.groups < 1 || o.groups > roster.MaxGroups {
				return errors.New("--groups 仅适用于小组课，取值 1–30")
			}
			form.Set("course", "groups")
			form.Set("groups", strconv.Itoa(o.groups))
			form.Set("no_finale", "1")
		}
		fmt.Fprintf(out, "开期 %s · %s · %s · %s · %s · 截止 %s\n", o.session, p.Title, o.school, o.date, o.kind, o.deadline)
		return o.change(ctx, c, out, path, form)
	}
	for _, s := range p.Sessions {
		if s.Number == number {
			fmt.Fprintf(out, "%s · %s · %s · %s · %s\n", o.session, p.Title, s.Title, s.School, s.HeldOn)
			return o.period(ctx, c, s, in, out)
		}
	}
	return errors.New("未找到获授权的期次，请用 camp project list 核对")
}

func (o options) change(ctx context.Context, c *client, out io.Writer, path string, form url.Values) error {
	if !o.apply {
		fmt.Fprintln(out, "未写入；确认后追加 --apply")
		return nil
	}
	next, err := c.submit(ctx, path, form)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "已提交", strings.SplitN(next, "?notice=", 2)[0])
	return nil
}

func (o options) period(ctx context.Context, c *client, s project.Session, in io.Reader, out io.Writer) error {
	if !s.CanManage {
		return errors.New("需要本期负责人或总管理员权限")
	}
	prefix, param := "/admin", "activity"
	group := s.Kind == "collaborative"
	if group {
		prefix, param = "/admin/collaborative", "campaign"
	}
	query := url.Values{param: {fmt.Sprint(s.ID)}}
	switch o.command {
	case "qr export", "works export":
		file := "/export"
		if o.command == "qr export" {
			file = "/qr-zip"
			if o.class != "" {
				query.Set("class", o.class)
			}
		}
		if err := c.download(ctx, prefix+file+"?"+query.Encode(), o.output); err != nil {
			return err
		}
		fmt.Fprintln(out, "已保存", o.output)
		return nil
	case "session archive", "session restore":
		path := fmt.Sprintf("/admin/activities/%d", s.ID)
		if group {
			path = prefix + "/campaigns?" + query.Encode()
		}
		action := strings.TrimPrefix(o.command, "session ")
		fmt.Fprintln(out, "操作：", action)
		return o.change(ctx, c, out, path, url.Values{"action": {action}})
	case "teachers assign":
		if o.teacher == "" || (o.role != "owner" && o.role != "assistant") {
			return errors.New("请指定 --teacher 账号和 --role owner 或 assistant")
		}
		if o.role == "owner" {
			fmt.Fprintln(out, "将替换本期负责人：", o.teacher)
		} else {
			fmt.Fprintln(out, "将添加助教：", o.teacher)
		}
		return o.change(ctx, c, out, "/admin/team", url.Values{"action": {o.role}, "username": {o.teacher}, "kind": {s.Kind}, "activity_id": {fmt.Sprint(s.ID)}})
	}
	if s.Archived {
		return errors.New("本期已归档，不能导入名单")
	}
	if group && o.class != "" || !group && strings.TrimSpace(o.class) == "" {
		return errors.New("个人创作需要 --class；小组研学请把班级放在名单第一列，不传 --class")
	}
	data, err := io.ReadAll(io.LimitReader(in, 256<<10+1))
	if err != nil {
		return err
	}
	form := url.Values{"action": {"preview"}}
	if group {
		prefix += "/students"
		form.Set("roster_text", string(data))
	} else {
		form.Set("class_name", o.class)
		form.Set("names", string(data))
	}
	if len(form.Encode())+80 > 256<<10 {
		return errors.New("名单超出表单限制，请分批导入")
	}
	path := prefix + "?" + query.Encode()
	var preview roster.Preview
	if err := c.json(ctx, path, form, &preview); err != nil {
		return err
	}
	fmt.Fprintf(out, "新增 %d 人，保留原码 %d 人，冲突 %d 人，错误 %d 处\n", preview.NewCount, preview.Unchanged, preview.ConflictCount, preview.ErrorCount)
	if preview.ErrorCount > 0 || preview.ConflictCount > 0 {
		for i, r := range preview.Rows {
			if r.Status == "error" || r.Status == "update_conflict" {
				line := r.Line
				if line == 0 {
					line = i + 1
				}
				fmt.Fprintf(out, "第 %d 条：%s\n", line, r.Detail)
			}
		}
		return errors.New("未导入，请修改名单或在网页核对冲突")
	}
	form.Set("action", "commit")
	return o.change(ctx, c, out, path, form)
}
