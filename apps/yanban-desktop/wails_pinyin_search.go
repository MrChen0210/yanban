package main

// BATCH9: 全文 + 拼音统一搜索工具（纯标准库，无第三方拼音库）。
//
// 覆盖边界（如实标注，不是全量拼音引擎）：
//   - 内置常用汉字（办公/科研/水文/环境/财务/IT/常见地名与人名用字）的拼音全拼与首字母，
//     内建多音字常见读音（重 chong/zhong、行 xing/hang、长 chang/zhang、乐 le/yue、
//     朝 chao/zhao、会 hui/kuai、调 diao/tiao、都 du/dou、厦 xia/sha、藏 cang/zang、
//     参 can/shen、差 cha/chai、单 dan/shan、和 he/huo、强 qiang/jiang、校 xiao/jiao、
//     省 sheng/xing、系 xi/ji、率 lv/shuai、绿 lv/lu、着 zhe/zhao/zhuo 等）；
//   - 生僻字/未收录汉字不伪造全拼（仅保留原有首字母兜底），多音字按全部常见读音生成
//     有限组合（最多 32/64 个变体），不做声调与分词；
//   - 排序优先级：精确 > 前缀 > 包含 > 拼音；同层按字段权重（名称/标题优先）与原始分数；
//   - 空查询与超长查询（>128 字）由调用方明确处理，不静默执行模糊匹配。

import (
	"sort"
	"strings"
	"sync"
	"unicode"
)

const unifiedSearchMaxQueryRunes = 128

// BATCH13: 搜索拼音变体有界缓存（性能优化）：对同一文本（标题/正文片段）跨多次查询复用
// searchPinyinVariants 结果，避免万级条目每次搜索都重新构造多音字组合。
// 双重上限（条目数 + 估算字节数）超限自动清空，不无限涨内存；缓存内容只读，调用方不得修改返回值。
type searchPinyinCacheEntry struct {
	variants []pinyinVariant
	weight   int
}

var searchPinyinVariantCache = struct {
	mu      sync.Mutex
	entries map[string]searchPinyinCacheEntry
	bytes   int
	hits    int64
	misses  int64
}{
	entries: map[string]searchPinyinCacheEntry{},
}

const (
	searchVariantCacheMaxEntries = 16000
	searchVariantCacheMaxBytes   = 32 << 20
)

func searchTextVariantsCached(text string) []pinyinVariant {
	searchPinyinVariantCache.mu.Lock()
	if ent, ok := searchPinyinVariantCache.entries[text]; ok {
		searchPinyinVariantCache.hits++
		searchPinyinVariantCache.mu.Unlock()
		return ent.variants
	}
	searchPinyinVariantCache.misses++
	searchPinyinVariantCache.mu.Unlock()

	variants := searchPinyinVariants(text, 32)
	// 原有首字母表兜底（含未收录全拼映射的字），用于首字母查询。
	if ini := artifactPinyinInitials(text); ini != "" {
		found := false
		for _, v := range variants {
			if v.Initials == ini {
				found = true
				break
			}
		}
		if !found {
			variants = append(variants, pinyinVariant{Initials: ini})
		}
	}
	weight := len(text)
	for _, v := range variants {
		weight += len(v.Full) + len(v.Initials) + 64
	}
	searchPinyinVariantCache.mu.Lock()
	if _, exists := searchPinyinVariantCache.entries[text]; !exists {
		if len(searchPinyinVariantCache.entries) >= searchVariantCacheMaxEntries ||
			searchPinyinVariantCache.bytes+weight > searchVariantCacheMaxBytes {
			// 清空后重新填充，保持 O(1) 查询与严格有界内存。
			searchPinyinVariantCache.entries = map[string]searchPinyinCacheEntry{}
			searchPinyinVariantCache.bytes = 0
		}
		searchPinyinVariantCache.entries[text] = searchPinyinCacheEntry{variants: variants, weight: weight}
		searchPinyinVariantCache.bytes += weight
	}
	searchPinyinVariantCache.mu.Unlock()
	return variants
}

func searchPinyinCacheStats() map[string]any {
	searchPinyinVariantCache.mu.Lock()
	defer searchPinyinVariantCache.mu.Unlock()
	return map[string]any{
		"entries": len(searchPinyinVariantCache.entries), "estimated_bytes": searchPinyinVariantCache.bytes,
		"hits": searchPinyinVariantCache.hits, "misses": searchPinyinVariantCache.misses,
		"max_entries": searchVariantCacheMaxEntries, "max_bytes": searchVariantCacheMaxBytes,
	}
}

func searchPinyinCacheReset() {
	searchPinyinVariantCache.mu.Lock()
	searchPinyinVariantCache.entries = map[string]searchPinyinCacheEntry{}
	searchPinyinVariantCache.bytes = 0
	searchPinyinVariantCache.hits = 0
	searchPinyinVariantCache.misses = 0
	searchPinyinVariantCache.mu.Unlock()
}

// pinyinSyllableChars: 无调拼音音节 -> 常用汉字。多音字在多个音节里出现即形成多读音。
var pinyinSyllableChars = map[string]string{
	"a": "阿啊", "ai": "哎哀挨爱碍", "an": "安按案岸暗铵", "ang": "昂", "ao": "奥澳",
	"ba": "八巴吧拔把爸", "bai": "白百摆败拜", "ban": "班般搬板版办半伴", "bang": "帮", "bao": "包宝保报抱",
	"bei": "北备背被", "ben": "本", "bi": "比笔必毕闭", "bian": "边变便遍", "biao": "标表",
	"bie": "别", "bin": "宾", "bing": "冰并病", "bo": "拨波播伯驳", "bu": "补不布步部",
	"ca": "擦", "cai": "才材财采彩菜", "can": "参餐残", "cang": "藏", "cao": "操草", "ce": "策侧测",
	"ceng": "层曾", "cha": "插查茶察差", "chai": "差", "chan": "产", "chang": "长常场厂尝偿畅唱",
	"chao": "超朝潮", "che": "车彻撤", "chen": "沉陈", "cheng": "称城成呈承程", "chi": "吃迟持池",
	"chong": "充冲虫重", "chou": "抽仇筹丑", "chu": "出初除厨础处触", "chuan": "川穿传船",
	"chuang": "窗创", "chui": "吹", "chun": "春", "ci": "词辞次此", "cong": "从聪匆", "cou": "凑", "cu": "粗醋促", "cuan": "窜", "cui": "催脆",
	"cun": "村存", "cuo": "错", "da": "答达打大", "dai": "呆代带待贷", "dan": "担单但蛋",
	"dang": "当党挡档", "dao": "刀导岛倒到盗道", "de": "得德的", "dei": "得", "deng": "灯登等", "di": "低堤滴敌底地弟第帝的",
	"dian": "点电垫", "diao": "掉调", "die": "跌", "ding": "定订", "diu": "丢",
	"dong": "东冬懂动", "dou": "都斗豆", "du": "独读堵度渡", "duan": "端短段断", "dui": "堆队对",
	"duo": "多夺", "e": "额饿恶", "ei": "诶", "en": "恩", "er": "儿而耳二", "fa": "发法", "fan": "反返范饭",
	"fang": "方房防仿访放", "fei": "飞非肥废费", "fen": "分份", "feng": "风封丰峰锋蜂疯", "fo": "佛",
	"fou": "否", "fu": "夫扶服福府副富复付负妇附氟",
	"gai": "该改概", "gan": "干甘肝敢感", "gang": "刚钢岗港", "gao": "高搞告稿",
	"ge": "哥歌格个各", "gei": "给", "gen": "根跟", "geng": "更", "gong": "工公供功攻共宫",
	"gou": "构够购", "gu": "估姑古谷股骨鼓固故顾", "gua": "瓜", "guai": "乖怪", "guan": "关观官管馆惯",
	"guang": "光广", "gui": "规归鬼贵", "gun": "滚", "guo": "国果过",
	"ha": "哈", "hai": "还孩海害", "han": "含寒喊汉汗", "hang": "行航", "hao": "好号",
	"he": "喝合何和河核盒贺", "hei": "黑", "hen": "很恨", "heng": "横", "hong": "红洪鸿",
	"hou": "后候厚", "hu": "呼忽湖户互护", "hua": "花华划化话画", "huai": "怀坏", "huan": "欢环还换缓幻",
	"huang": "黄", "hui": "回会汇绘恢", "hun": "婚混", "huo": "活火或货获和",
	"ji": "击机鸡积基激及级极即急集几己挤计记纪技既际季寄系", "jia": "加家佳甲价假架",
	"jian": "坚间肩监减简见件建健剑渐践键检荐", "jiang": "将江讲奖降强", "jiao": "交教叫脚校",
	"jie": "节结解姐借介界接街", "jin": "今金仅紧尽进近禁", "jing": "京经精景警净静境",
	"jiu": "究九久酒旧救就", "ju": "居局举句具剧据距聚巨拒", "juan": "捐卷倦", "jue": "决绝",
	"jun": "军均", "ka": "卡", "kai": "开", "kan": "看考", "kang": "抗康", "kao": "考靠烤",
	"ke": "科可渴克刻客课", "ken": "肯", "kong": "空孔控", "kou": "口扣",
	"ku": "哭苦库裤", "kua": "夸垮跨", "kuai": "会快块", "kuan": "宽款", "kuang": "况矿",
	"kui": "亏", "kun": "困", "kuo": "扩", "la": "拉啦", "lai": "来", "lan": "兰蓝栏览",
	"lang": "朗浪", "lao": "劳老", "le": "乐了", "lei": "雷累类", "leng": "冷",
	"li": "离理李里礼力历立利例励律", "lia": "俩", "lian": "连联脸练炼", "liang": "良凉粮两亮量",
	"liao": "料疗聊辽", "lie": "列烈", "lin": "林临邻磷", "ling": "零灵领另令", "liu": "留流六硫",
	"long": "龙", "lou": "楼", "lu": "炉路录陆露绿", "lv": "旅绿率", "luan": "乱",
	"lue": "略", "lun": "伦论轮", "luo": "罗落络", "ma": "妈麻马吗码嘛", "mai": "买迈卖",
	"man": "满慢漫", "mang": "忙", "mao": "毛矛", "me": "么", "mei": "没美妹",
	"men": "门们", "meng": "梦", "mi": "密秘", "mian": "面眠", "miao": "苗秒妙", "mie": "灭",
	"min": "民敏", "ming": "名明命", "miu": "谬", "mo": "摸模魔没", "mou": "某谋", "mu": "母木目", "na": "拿哪那",
	"nai": "奶", "nan": "男南难", "nang": "囊", "nao": "脑闹", "ne": "呢", "nei": "内", "nen": "嫩",
	"neng": "能", "ni": "你", "nian": "年念", "niang": "娘", "niao": "鸟", "nie": "捏聂", "ning": "宁凝",
	"nin": "您", "niu": "牛", "nong": "农", "nu": "努", "nuo": "挪诺", "nv": "女", "nve": "虐",
	"nuan": "暖", "ou": "欧", "pa": "爬怕", "pai": "拍排牌派", "pan": "盘判盼",
	"pang": "旁胖", "pao": "跑泡", "pei": "陪培赔配", "pen": "喷", "peng": "朋碰",
	"pi": "批皮匹", "pian": "片便篇骗偏", "piao": "飘票", "pie": "撇", "pin": "拼品贫频", "ping": "平评凭瓶苹屏",
	"po": "破迫坡婆", "pu": "普铺谱",
	"qi": "七期妻其奇齐企起气汽弃器骑棋旗", "qia": "恰", "qian": "千迁签前钱潜浅铅谦", "qiang": "强墙抢枪",
	"qiao": "敲桥侨巧", "qie": "切且窃", "qin": "亲侵勤秦琴", "qing": "轻清情请庆倾晴", "qiong": "穷",
	"qiu": "秋求球", "qu": "区曲取去趣趋", "quan": "全权劝", "que": "缺却确", "qun": "群",
	"ran": "然燃染", "rang": "让", "rao": "绕", "re": "热", "ren": "人仁忍认任", "reng": "扔",
	"ri": "日", "rong": "容荣融熔", "rou": "肉", "ru": "如入", "ruan": "软", "rui": "锐瑞",
	"ruo": "若弱", "run": "润闰", "sa": "撒洒萨", "sai": "塞赛腮", "san": "三散", "sang": "桑嗓", "sao": "扫嫂", "se": "色", "sen": "森", "seng": "僧", "sha": "杀沙厦傻纱",
	"shai": "色晒", "shan": "山删闪善单扇擅", "shang": "商伤赏上尚", "shao": "少绍烧稍", "she": "舍设社射涉摄蛇",
	"shen": "申伸身深神审参什肾慎渗砷", "sheng": "升生声省胜圣盛剩", "shi": "是师失施十石时识实食使史始市示世式事势试视室适释湿诗",
	"shou": "收手守首受售瘦寿", "shu": "书叔输熟属树数述术束舒署", "shua": "刷", "shuai": "率帅", "shuan": "栓", "shuang": "双爽", "shuo": "说", "shui": "水税睡谁",
	"shei": "谁", "shun": "顺", "si": "司丝私思死四斯", "song": "送松宋", "sou": "搜", "su": "苏速宿素塑诉", "suan": "算酸蒜",
	"sui": "虽随岁碎遂", "sun": "孙损笋", "suo": "所索", "ta": "他她它塔踏", "tai": "台抬太态泰胎",
	"tan": "谈弹探叹碳", "tang": "汤唐堂糖躺趟", "tao": "讨套逃", "te": "特", "teng": "疼",
	"ti": "提题体替踢梯", "tian": "天田甜填添", "tiao": "条跳调挑", "tie": "贴铁帖", "ting": "听停厅挺庭",
	"tong": "通同铜统痛童桶筒", "tou": "头透投", "tu": "图涂土兔吐途突徒", "tuan": "团", "tui": "推退腿",
	"tun": "吞", "tuo": "脱", "wa": "挖娃瓦", "wai": "外歪", "wan": "完玩晚万弯湾",
	"wang": "王网往忘望旺", "wei": "危围唯维伟尾委卫为未位味微威违胃喂", "wen": "温文闻问稳纹", "weng": "翁",
	"wo": "我握窝", "wu": "屋无五午武舞务物误雾污吴悟勿", "xi": "西吸希息习喜系细析稀溪洗戏席",
	"xia": "下夏厦辖", "xian": "先仙鲜显现线限县献险闲", "xiang": "相向像项想响乡香箱", "xiao": "小效校笑晓消销肖",
	"xie": "些谢写协鞋斜携", "xin": "心新信辛", "xing": "星行兴型形性幸姓省醒", "xiong": "兄胸雄", "xiu": "休修秀",
	"xu": "需许序续须虚绪", "xuan": "宣选悬旋玄", "xue": "学雪血", "xun": "寻迅训讯循巡询",
	"ya": "压呀牙亚押", "yan": "烟言严研盐颜眼演验沿延岩燕", "yang": "羊阳样养洋央杨扬氧", "yao": "要药邀腰摇遥咬",
	"ye": "也业夜叶页液野爷", "yi": "一衣医依以已艺议易意义益异移疑宜仪遗亿忆译", "yin": "因音银引印饮隐阴", "ying": "应英迎营影映硬赢盈婴鹰",
	"yo": "哟", "yong": "拥永用勇涌泳", "you": "优由邮油游友有又右尤幼诱悠", "yu": "于余鱼与宇语雨遇育预域玉渔娱欲愈",
	"yuan": "员原圆源远院愿元园援缘", "yue": "约月越乐阅悦跃", "yun": "云运允韵",
	"za": "杂砸", "zai": "灾载再在栽", "zan": "暂赞", "zao": "早造遭燥", "ze": "责则择泽", "zen": "怎",
	"zeng": "增曾赠", "zha": "扎炸眨渣", "zhai": "摘窄债宅", "zhan": "占粘展站战",
	"zhang": "张章掌长涨账", "zhao": "招找照着朝召", "zhe": "者这着折", "zhen": "真针阵珍镇振震诊",
	"zheng": "争整正证政征挣症郑", "zhi": "之支知织直值职止只纸指至志制治质智置致植执",
	"zhong": "中终钟种众重忠肿", "zhou": "周洲轴州舟粥", "zhu": "朱珠主住助注祝猪竹筑驻",
	"zhua": "抓", "zhuai": "拽", "zhuan": "专转传砖赚", "zhuang": "装状庄壮撞", "zhui": "追坠", "zhun": "准", "zhuo": "桌着捉",
	"zi": "资子字自紫姿咨滋", "zong": "总综宗纵", "zou": "走奏", "zu": "租足族组祖阻",
	"zuan": "钻", "zui": "最嘴醉罪", "zun": "尊遵", "zuo": "左作坐座做昨",
	"zang": "藏脏", "zei": "贼",
}

var unifiedPinyinReadings map[rune][]string

func init() {
	unifiedPinyinReadings = map[rune][]string{}
	for syl, chars := range pinyinSyllableChars {
		for _, r := range chars {
			seen := false
			for _, old := range unifiedPinyinReadings[r] {
				if old == syl {
					seen = true
					break
				}
			}
			if !seen {
				unifiedPinyinReadings[r] = append(unifiedPinyinReadings[r], syl)
			}
		}
	}
	// BATCH11: 合并 Unihan 常用字扩充映射（kMandarin 主读音 + kHanyuPinyin 至多 3 个常见读音）。
	for r, raw := range pinyinUnihanExtraReadings {
		for _, syl := range strings.Split(raw, ",") {
			syl = strings.TrimSpace(syl)
			if syl == "" {
				continue
			}
			seen := false
			for _, old := range unifiedPinyinReadings[r] {
				if old == syl {
					seen = true
					break
				}
			}
			if !seen {
				unifiedPinyinReadings[r] = append(unifiedPinyinReadings[r], syl)
			}
		}
	}
	// 稳定多读音顺序（按二进制排序），避免测试/输出顺序不确定。
	for r := range unifiedPinyinReadings {
		sort.Strings(unifiedPinyinReadings[r])
	}
}

// searchCompact 小写化并移除所有空白（大小写与空格容错），同时去掉首尾空白。
func searchCompact(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || r == '\u3000' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func searchHasASCIILetter(q string) bool {
	for _, r := range q {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return true
		}
	}
	return false
}

func searchHasHan(q string) bool {
	for _, r := range q {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

type pinyinVariant struct {
	Full     string
	Initials string
}

func pinyinCharOptions(r rune) []string {
	if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
		return []string{string(r)}
	}
	if r >= 'A' && r <= 'Z' {
		return []string{string(r + ('a' - 'A'))}
	}
	if r < 128 {
		return nil
	}
	if opts := unifiedPinyinReadings[r]; len(opts) > 0 {
		return opts
	}
	return nil
}

// searchPinyinVariants 按字符读音组合生成全拼与首字母变体（多音字组合封顶 maxVariants）。
func searchPinyinVariants(text string, maxVariants int) []pinyinVariant {
	if maxVariants <= 0 {
		maxVariants = 32
	}
	// BATCH11: 多音字映射扩充到 884 个后，若按笛卡尔积穷举会在长标题前部就占满 32 个上限，
	// 导致后部多音字（如“音乐”的 乐 yue）读法被截断。改为：先保留全主读音基线，再按
	// “每字至少覆盖第一个备选读音”的顺序生成单字替换变体，有余量再补双字组合，保证
	// 每个多音字的常见读音在长文本中也可命中。
	type charSlot struct {
		opts []string
	}
	slots := []charSlot{}
	for _, r := range strings.ToLower(text) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		opts := pinyinCharOptions(r)
		if len(opts) == 0 {
			continue
		}
		slots = append(slots, charSlot{opts: opts})
	}
	if len(slots) == 0 {
		return []pinyinVariant{{}}
	}
	build := func(slotAlt map[int]int) pinyinVariant {
		var full, ini strings.Builder
		for i, sl := range slots {
			idx := 0
			if alt, ok := slotAlt[i]; ok && alt > 0 && alt < len(sl.opts) {
				idx = alt
			}
			o := sl.opts[idx]
			full.WriteString(o)
			if len(o) > 0 {
				ini.WriteByte(o[0])
			}
		}
		return pinyinVariant{Full: full.String(), Initials: ini.String()}
	}
	seen := map[string]bool{}
	variants := make([]pinyinVariant, 0, maxVariants)
	add := func(v pinyinVariant) {
		if len(variants) >= maxVariants {
			return
		}
		key := v.Full + "\x00" + v.Initials
		if seen[key] {
			return
		}
		seen[key] = true
		variants = append(variants, v)
	}
	add(build(nil))
	// 1) 单字备选：外层按备选序号、内层按字序，保证每个多音字都先拿到第一个备选读音。
	maxOpts := 1
	for _, sl := range slots {
		if len(sl.opts) > maxOpts {
			maxOpts = len(sl.opts)
		}
	}
	for alt := 1; alt < maxOpts && len(variants) < maxVariants; alt++ {
		for i, sl := range slots {
			if alt >= len(sl.opts) {
				continue
			}
			add(build(map[int]int{i: alt}))
			if len(variants) >= maxVariants {
				break
			}
		}
	}
	// 2) 有余量时补双字组合（只取各字第一个备选），覆盖双多音字组合查询。
	if len(variants) < maxVariants {
		multi := []int{}
		for i, sl := range slots {
			if len(sl.opts) > 1 {
				multi = append(multi, i)
			}
		}
		for a := 0; a < len(multi) && len(variants) < maxVariants; a++ {
			for b := a + 1; b < len(multi) && len(variants) < maxVariants; b++ {
				add(build(map[int]int{multi[a]: 1, multi[b]: 1}))
			}
		}
	}
	return variants
}

// searchQueryPinyin 把查询（纯拼音/首字母/汉字+拼音混合）转换为可匹配的拼音串变体：
// 汉字按读音转全拼，ASCII 字母数字原样保留并忽略空白。纯汉字查询不走拼音匹配。
func searchQueryPinyin(q string) []string {
	if !searchHasASCIILetter(q) {
		return nil
	}
	parts := searchPinyinVariants(searchCompact(q), 32)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.Full != "" {
			out = append(out, p.Full)
		}
	}
	return out
}

type searchField struct {
	Name   string
	Text   string
	Weight int // 标题/名称等主字段权重高（20），正文/描述 0
}

type searchMatch struct {
	Score    int
	Kind     string // exact|prefix|contains|pinyin
	Field    string
	RankTier int // exact=4 prefix=3 contains=2 pinyin=1
}

type searchQueryInfo struct {
	Raw         string
	Compact     string
	Empty       bool
	TooLong     bool
	HasASCII    bool
	Segments    []string // 按空白及中英文边界切分的混合查询段
	PinyinQuery []string
}

func splitSearchQuerySegments(q string) []string {
	out := []string{}
	for _, word := range strings.Fields(strings.TrimSpace(q)) {
		var cur []rune
		curHan := false
		flush := func() {
			if len(cur) > 0 {
				out = append(out, string(cur))
				cur = cur[:0]
			}
		}
		for _, r := range word {
			isHan := unicode.Is(unicode.Han, r)
			isAlnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
			if !isHan && !isAlnum {
				flush()
				continue
			}
			if len(cur) > 0 && isHan != curHan {
				flush()
			}
			curHan = isHan
			if !isHan {
				if r >= 'A' && r <= 'Z' {
					r += 'a' - 'A'
				}
			}
			cur = append(cur, r)
		}
		flush()
	}
	return out
}

func newSearchQueryInfo(q string) searchQueryInfo {
	trimmed := strings.TrimSpace(q)
	info := searchQueryInfo{Raw: trimmed}
	if trimmed == "" {
		info.Empty = true
		return info
	}
	if len([]rune(trimmed)) > unifiedSearchMaxQueryRunes {
		info.TooLong = true
		return info
	}
	info.Compact = searchCompact(trimmed)
	if info.Compact == "" {
		info.Empty = true
		return info
	}
	info.HasASCII = searchHasASCIILetter(trimmed)
	info.Segments = splitSearchQuerySegments(trimmed)
	info.PinyinQuery = searchQueryPinyin(trimmed)
	return info
}

// Match 计算查询对一组字段的最佳匹配等级与分数；0 表示不命中。
// BATCH13 性能优化：先做一遍原文匹配；原文命中分数（≥200）高于拼音/混合命中上限
// （140+最大字段权重，当前权重 ≤20 时上限 160），因此原文已命中时直接返回，不再为
// 每个字段构造拼音变体；未命中原文的字段才进入拼音/混合匹配。匹配结果与分数保持不变。
func (q searchQueryInfo) Match(fields ...searchField) searchMatch {
	best := searchMatch{}
	if q.Empty || q.TooLong || q.Compact == "" {
		return best
	}
	consider := func(score int, kind, field string, tier int) {
		if score > best.Score {
			best = searchMatch{Score: score, Kind: kind, Field: field, RankTier: tier}
		}
	}
	raws := make([]string, len(fields))
	maxWeight := 0
	for i, f := range fields {
		if f.Weight > maxWeight {
			maxWeight = f.Weight
		}
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		raw := searchCompact(f.Text)
		raws[i] = raw
		if raw == "" {
			continue
		}
		if raw == q.Compact {
			consider(400+f.Weight, "exact", f.Name, 4)
		} else if strings.HasPrefix(raw, q.Compact) {
			consider(300+f.Weight, "prefix", f.Name, 3)
		} else if strings.Contains(raw, q.Compact) {
			consider(200+f.Weight, "contains", f.Name, 2)
		}
	}
	if best.Score > 0 && best.Score > 140+maxWeight {
		return best
	}
	for i, f := range fields {
		raw := raws[i]
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		if !q.HasASCII && len(q.PinyinQuery) == 0 {
			continue
		}
		// 拼音匹配：只对主字段和有限正文（最多 1024 个字符）生成变体，防止大正文指数开销。
		// BATCH13: 变体生成结果走包级有界缓存，跨查询复用（同上限 1024 字）。
		text := f.Text
		if rr := []rune(text); len(rr) > 1024 {
			text = string(rr[:1024])
		}
		variants := searchTextVariantsCached(text)
		for _, v := range variants {
			if v.Full != "" {
				for _, qv := range q.PinyinQuery {
					if qv == "" {
						continue
					}
					if v.Full == qv {
						consider(140+f.Weight, "pinyin", f.Name, 1)
					} else if strings.HasPrefix(v.Full, qv) {
						consider(125+f.Weight, "pinyin", f.Name, 1)
					} else if strings.Contains(v.Full, qv) {
						consider(105+f.Weight, "pinyin", f.Name, 1)
					}
				}
			}
			if v.Initials != "" {
				// 首字母/缩写查询（可含空格，Compact 后匹配），对纯 ASCII 查询生效。
				if !searchHasHan(q.Raw) {
					if v.Initials == q.Compact {
						consider(140+f.Weight, "pinyin", f.Name, 1)
					} else if strings.HasPrefix(v.Initials, q.Compact) {
						consider(125+f.Weight, "pinyin", f.Name, 1)
					} else if strings.Contains(v.Initials, q.Compact) {
						consider(105+f.Weight, "pinyin", f.Name, 1)
					}
				}
			}
		}
		// 汉字+拼音混合查询（可含空格/非连续片段）：每段分别匹配原文（汉字段）或原文/全拼/首字母（ASCII 段）。
		if len(q.Segments) > 1 {
			allOK := true
			hasASCII := false
			for _, seg := range q.Segments {
				if searchHasHan(seg) {
					if !strings.Contains(raw, seg) {
						allOK = false
						break
					}
					continue
				}
				hasASCII = true
				segMatched := strings.Contains(raw, seg)
				if !segMatched {
					for _, v := range variants {
						if seg != "" && (strings.Contains(v.Full, seg) || strings.Contains(v.Initials, seg)) {
							segMatched = true
							break
						}
					}
				}
				if !segMatched {
					allOK = false
					break
				}
			}
			if allOK && hasASCII {
				consider(130+f.Weight, "pinyin", f.Name, 1)
			}
		}
	}
	return best
}

// searchMatchSingle 便捷函数：匹配单文本（含多字段权重封装），返回是否命中。
func searchMatchSingle(q searchQueryInfo, fieldName, text string, weight int) searchMatch {
	return q.Match(searchField{Name: fieldName, Text: text, Weight: weight})
}
