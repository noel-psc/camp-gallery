package collaborative

type collaborativeStationSeed struct {
	StationNo    int
	HistoryOrder int
	Name         string
	HistTime     string
	Location     string
	MapX         int
	MapY         int
	Story        string
	SourceLabel  string
	SourceURL    string
	TaskSummary  string
	IsFinale     bool
}

const (
	MarchTitle               = "追寻长征烽火迹，AI激扬少年志"
	MarchSource              = "中国军网《红二十五军长征》"
	MarchURL                 = "http://www.81.cn/yljnt_208627/lsda_208656/16499156.html"
	collaborativeGansuSource = "中共甘肃省委党史研究室《红二十五军长征在甘肃的历程》"
	GansuURL                 = "https://www.cngsda.net/shjj/33212.jhtml"
)

// StationNo is the permanent key for links and terrain. HistoryOrder is
// the course sequence and determines the initial group assignment.
var DefaultStations = []collaborativeStationSeed{
	{1, 1, "何家冲", "1934年11月16日", "河南省罗山县何家冲", 845, 495, "红二十五军的两千九百多名指战员从何家冲出发。11月17日晚，队伍从信阳城南越过平汉铁路，随后进入桐柏山区。", "河南省委党史和地方史志研究室《红二十五军的长征》", "https://www.dswxyjy.org.cn/n1/2026/0903/c244516-40791810.html", "结合集结出发故事完成第1站创意作品与体会记录。", false},
	{2, 2, "独树镇", "1934年11月26日至27日", "河南省方城县独树镇", 755, 435, "红二十五军在独树镇外的七里岗一带遇上寒潮和雨雪，冒着风雪战斗。部队当夜改道，27日拂晓进入伏牛山东麓，突破了包围。", "《解放军报》血战独树镇", "http://www.81.cn/js_208592/16353834.html", "记录第2站合作挑战过程、作品照片与心得。", false},
	{3, 3, "庾家河", "1934年12月9日至10日", "陕西省丹凤县庾家河", 620, 425, "队伍从河南进入陕南，在庾家河宿营。第二天，省委在这里开会，决定留下来创建鄂豫陕革命根据地。过了半年多，红二十五军才继续向西出发。", MarchSource, MarchURL, "整理第3站主题创作、实践记录与感想。", false},
	{4, 4, "两当", "1935年8月3日", "甘肃省两当县", 425, 470, "从陕西凤县双石铺出发后，红二十五军进入甘肃，攻占两当县城。战士们帮当地群众抢收庄稼，随后向天水方向进发。", collaborativeGansuSource, GansuURL, "展示第4站设计作品、制作过程与感悟。", false},
	{5, 6, "六盘山", "1935年8月中旬", "宁夏隆德一带的六盘山", 340, 255, "红二十五军从静宁以北转向东行，经过隆德，连夜翻越六盘山，向平凉方向前进。这次翻山比中央红军经过六盘山早。", collaborativeGansuSource, GansuURL, "围绕翻越难关主题提交第6组作品、视频或感想。", false},
	{6, 5, "静宁", "1935年8月中旬", "甘肃省静宁县", 230, 345, "红二十五军渡过渭河，经秦安北上，来到静宁一带。队伍在单家集、兴隆镇一带短暂休整，战士们尊重当地回族群众的风俗习惯。", collaborativeGansuSource, GansuURL, "记录第5组在静宁站的研究创作与体会。", false},
	{7, 7, "四坡村", "1935年8月21日", "甘肃省泾川县四坡村一带", 490, 315, "红二十五军在泾川渡汭河时，山洪把队伍隔在两岸。四坡村一带发生战斗，军政委吴焕先在战斗中牺牲。", collaborativeGansuSource, GansuURL, "上传第7站小组制作照片、过程记录与心得。", false},
	{8, 8, "安口窑", "1935年8月下旬", "甘肃省华亭市安口镇一带", 385, 370, "四坡村战斗后，红二十五军曾在灵台、崇信、华亭安口和陕西陇县等地回旋，打听中央红军的消息。地图上向西折返的箭头就表示这段行程。", collaborativeGansuSource, GansuURL, "提交第8站主题作品、手工记录与感想。", false},
	{9, 9, "永宁山", "1935年9月9日", "陕西省志丹县永宁山一带", 545, 200, "红二十五军经陇东进入陕甘根据地，经过豹子川，来到保安县的永宁山。保安县就是今天的志丹县。", collaborativeGansuSource, GansuURL, "分享第9站作品、演示视频与创作感悟。", false},
	{10, 10, "永坪", "1935年9月15日抵达", "陕西省延川县永坪镇", 660, 165, "从何家冲出发约十个月后，红二十五军抵达永坪。第二天，队伍与红二十六军、红二十七军会师，随后合编为红十五军团。", MarchSource, MarchURL, "汇总全营成果大地图、集体合影、共同收尾说明与新年贺卡。", true},
}
