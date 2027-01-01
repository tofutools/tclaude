package db

import "database/sql"

// migrationStep is one entry in the ordered schema-migration chain: applying
// it advances the DB from schema version-1 to version. The whole chain is
// walked in order and every step whose version exceeds the DB's current
// schema version is applied. Each apply func bumps schema_version to its own
// version as its final (transactional) step, so the chain is crash-safe: a
// re-run resumes at whichever version last committed.
type migrationStep struct {
	version int
	apply   func(*sql.DB) error
}

// migrationSteps is the ordered schema-migration chain, one entry per version
// bump from v1→v2 up to the head (currentVersion). Adding a migration means
// writing its migrateV{n-1}toV{n} func and appending {n, migrateV{n-1}toV{n}}
// here (keep it sorted, contiguous, and in lockstep with currentVersion). The
// migrate() loop and TestMigrationStepsAreContiguous enforce that shape.
// Fixture tests that seed an old schema reach the head with
// applyMigrationsAfter, so they need no edit when a step is added.
var migrationSteps = []migrationStep{
	{2, migrateV1toV2},
	{3, migrateV2toV3},
	{4, migrateV3toV4},
	{5, migrateV4toV5},
	{6, migrateV5toV6},
	{7, migrateV6toV7},
	{8, migrateV7toV8},
	{9, migrateV8toV9},
	{10, migrateV9toV10},
	{11, migrateV10toV11},
	{12, migrateV11toV12},
	{13, migrateV12toV13},
	{14, migrateV13toV14},
	{15, migrateV14toV15},
	{16, migrateV15toV16},
	{17, migrateV16toV17},
	{18, migrateV17toV18},
	{19, migrateV18toV19},
	{20, migrateV19toV20},
	{21, migrateV20toV21},
	{22, migrateV21toV22},
	{23, migrateV22toV23},
	{24, migrateV23toV24},
	{25, migrateV24toV25},
	{26, migrateV25toV26},
	{27, migrateV26toV27},
	{28, migrateV27toV28},
	{29, migrateV28toV29},
	{30, migrateV29toV30},
	{31, migrateV30toV31},
	{32, migrateV31toV32},
	{33, migrateV32toV33},
	{34, migrateV33toV34},
	{35, migrateV34toV35},
	{36, migrateV35toV36},
	{37, migrateV36toV37},
	{38, migrateV37toV38},
	{39, migrateV38toV39},
	{40, migrateV39toV40},
	{41, migrateV40toV41},
	{42, migrateV41toV42},
	{43, migrateV42toV43},
	{44, migrateV43toV44},
	{45, migrateV44toV45},
	{46, migrateV45toV46},
	{47, migrateV46toV47},
	{48, migrateV47toV48},
	{49, migrateV48toV49},
	{50, migrateV49toV50},
	{51, migrateV50toV51},
	{52, migrateV51toV52},
	{53, migrateV52toV53},
	{54, migrateV53toV54},
	{55, migrateV54toV55},
	{56, migrateV55toV56},
	{57, migrateV56toV57},
	{58, migrateV57toV58},
	{59, migrateV58toV59},
	{60, migrateV59toV60},
	{61, migrateV60toV61},
	{62, migrateV61toV62},
	{63, migrateV62toV63},
	{64, migrateV63toV64},
	{65, migrateV64toV65},
	{66, migrateV65toV66},
	{67, migrateV66toV67},
	{68, migrateV67toV68},
	{69, migrateV68toV69},
	{70, migrateV69toV70},
	{71, migrateV70toV71},
	{72, migrateV71toV72},
	{73, migrateV72toV73},
	{74, migrateV73toV74},
	{75, migrateV74toV75},
	{76, migrateV75toV76},
	{77, migrateV76toV77},
	{78, migrateV77toV78},
	{79, migrateV78toV79},
	{80, migrateV79toV80},
	{81, migrateV80toV81},
	{82, migrateV81toV82},
	{83, migrateV82toV83},
	{84, migrateV83toV84},
	{85, migrateV84toV85},
	{86, migrateV85toV86},
	{87, migrateV86toV87},
	{88, migrateV87toV88},
	{89, migrateV88toV89},
	{90, migrateV89toV90},
	{91, migrateV90toV91},
	{92, migrateV91toV92},
	{93, migrateV92toV93},
	{94, migrateV93toV94},
	{95, migrateV94toV95},
	{96, migrateV95toV96},
	{97, migrateV96toV97},
	{98, migrateV97toV98},
	{99, migrateV98toV99},
	{100, migrateV99toV100},
	{101, migrateV100toV101},
	{102, migrateV101toV102},
	{103, migrateV102toV103},
	{104, migrateV103toV104},
	{105, migrateV104toV105},
	{106, migrateV105toV106},
	{107, migrateV106toV107},
	{108, migrateV107toV108},
	{109, migrateV108toV109},
	{110, migrateV109toV110},
	{111, migrateV110toV111},
	{112, migrateV111toV112},
	{113, migrateV112toV113},
	{114, migrateV113toV114},
	{115, migrateV114toV115},
	{116, migrateV115toV116},
	{117, migrateV116toV117},
	{118, migrateV117toV118},
	{119, migrateV118toV119},
	{120, migrateV119toV120},
	{121, migrateV120toV121},
	{122, migrateV121toV122},
	{123, migrateV122toV123},
	{124, migrateV123toV124},
	{125, migrateV124toV125},
	{126, migrateV125toV126},
	{127, migrateV126toV127},
	{128, migrateV127toV128},
	{129, migrateV128toV129},
	{130, migrateV129toV130},
	{131, migrateV130toV131},
	{132, migrateV131toV132},
	{133, migrateV132toV133},
	{134, migrateV133toV134},
	{135, migrateV134toV135},
	{136, migrateV135toV136},
	{137, migrateV136toV137},
	{138, migrateV137toV138},
	{139, migrateV138toV139},
	{140, migrateV139toV140},
	{141, migrateV140toV141},
	{142, migrateV141toV142},
	{143, migrateV142toV143},
	{144, migrateV143toV144},
	{145, migrateV144toV145},
	{146, migrateV145toV146},
	{147, migrateV146toV147},
	{148, migrateV147toV148},
	{149, migrateV148toV149},
	{150, migrateV149toV150},
	{151, migrateV150toV151},
	{152, migrateV151toV152},
	{153, migrateV152toV153},
	{154, migrateV153toV154},
	{155, migrateV154toV155},
	{156, migrateV155toV156},
	{157, migrateV156toV157},
	{158, migrateV157toV158},
	{159, migrateV158toV159},
	{160, migrateV159toV160},
	{161, migrateV160toV161},
	{162, migrateV161toV162},
	{163, migrateV162toV163},
	{164, migrateV163toV164},
	{165, migrateV164toV165},
	{166, migrateV165toV166},
	{167, migrateV166toV167},
	{168, migrateV167toV168},
	{169, migrateV168toV169},
	{170, migrateV169toV170},
	{171, migrateV170toV171},
	{172, migrateV171toV172},
	{173, migrateV172toV173},
	{174, migrateV173toV174},
	{175, migrateV174toV175},
	{176, migrateV175toV176},
	{177, migrateV176toV177},
	{178, migrateV177toV178},
	{179, migrateV178toV179},
	{180, migrateV179toV180},
	{181, migrateV180toV181},
	{182, migrateV181toV182},
	{183, migrateV182toV183},
	{184, migrateV183toV184},
	{185, migrateV184toV185},
	{186, migrateV185toV186},
	{187, migrateV186toV187},
	{188, migrateV187toV188},
	{189, migrateV188toV189},
	{190, migrateV189toV190},
	{191, migrateV190toV191},
	{192, migrateV191toV192},
	{193, migrateV192toV193},
	{194, migrateV193toV194},
	{195, migrateV194toV195},
	{196, migrateV195toV196},
	{197, migrateV196toV197},
	{198, migrateV197toV198},
	{199, migrateV198toV199},
	{200, migrateV199toV200},
	{201, migrateV200toV201},
	{202, migrateV201toV202},
	{203, migrateV202toV203},
	{204, migrateV203toV204},
	{205, migrateV204toV205},
	{206, migrateV205toV206},
	{207, migrateV206toV207},
	{208, migrateV207toV208},
	{209, migrateV208toV209},
	{210, migrateV209toV210},
	{211, migrateV210toV211},
	{212, migrateV211toV212},
	{213, migrateV212toV213},
	{214, migrateV213toV214},
	{215, migrateV214toV215},
	{216, migrateV215toV216},
	{217, migrateV216toV217},
	{218, migrateV217toV218},
	{219, migrateV218toV219},
	{220, migrateV219toV220},
	{221, migrateV220toV221},
	{222, migrateV221toV222},
	{223, migrateV222toV223},
	{224, migrateV223toV224},
	{225, migrateV224toV225},
	{226, migrateV225toV226},
	{227, migrateV226toV227},
	{228, migrateV227toV228},
	{229, migrateV228toV229},
	{230, migrateV229toV230},
	{231, migrateV230toV231},
	{232, migrateV231toV232},
	{233, migrateV232toV233},
	{234, migrateV233toV234},
	{235, migrateV234toV235},
	{236, migrateV235toV236},
	{237, migrateV236toV237},
	{238, migrateV237toV238},
	{239, migrateV238toV239},
	{240, migrateV239toV240},
	{241, migrateV240toV241},
	{242, migrateV241toV242},
	{243, migrateV242toV243},
	{244, migrateV243toV244},
	{245, migrateV244toV245},
	{246, migrateV245toV246},
	{247, migrateV246toV247},
	{248, migrateV247toV248},
	{249, migrateV248toV249},
	{250, migrateV249toV250},
	{251, migrateV250toV251},
	{252, migrateV251toV252},
	{253, migrateV252toV253},
	{254, migrateV253toV254},
	{255, migrateV254toV255},
	{256, migrateV255toV256},
	{257, migrateV256toV257},
	{258, migrateV257toV258},
	{259, migrateV258toV259},
	{260, migrateV259toV260},
	{261, migrateV260toV261},
	{262, migrateV261toV262},
	{263, migrateV262toV263},
	{264, migrateV263toV264},
	{265, migrateV264toV265},
	{266, migrateV265toV266},
	{267, migrateV266toV267},
	{268, migrateV267toV268},
	{269, migrateV268toV269},
	{270, migrateV269toV270},
	{271, migrateV270toV271},
	{272, migrateV271toV272},
	{273, migrateV272toV273},
	{274, migrateV273toV274},
	{275, migrateV274toV275},
	{276, migrateV275toV276},
	{277, migrateV276toV277},
	{278, migrateV277toV278},
	{279, migrateV278toV279},
	{280, migrateV279toV280},
	{281, migrateV280toV281},
	{282, migrateV281toV282},
	{283, migrateV282toV283},
	{284, migrateV283toV284},
	{285, migrateV284toV285},
	{286, migrateV285toV286},
	{287, migrateV286toV287},
	{288, migrateV287toV288},
	{289, migrateV288toV289},
	{290, migrateV289toV290},
	{291, migrateV290toV291},
	{292, migrateV291toV292},
	{293, migrateV292toV293},
	{294, migrateV293toV294},
	{295, migrateV294toV295},
	{296, migrateV295toV296},
	{297, migrateV296toV297},
	{298, migrateV297toV298},
	{299, migrateV298toV299},
	{300, migrateV299toV300},
	{301, migrateV300toV301},
	{302, migrateV301toV302},
	{303, migrateV302toV303},
	{304, migrateV303toV304},
	{305, migrateV304toV305},
	{306, migrateV305toV306},
	{307, migrateV306toV307},
	{308, migrateV307toV308},
	{309, migrateV308toV309},
	{310, migrateV309toV310},
	{311, migrateV310toV311},
	{312, migrateV311toV312},
	{313, migrateV312toV313},
	{314, migrateV313toV314},
	{315, migrateV314toV315},
	{316, migrateV315toV316},
	{317, migrateV316toV317},
	{318, migrateV317toV318},
	{319, migrateV318toV319},
	{320, migrateV319toV320},
	{321, migrateV320toV321},
	{322, migrateV321toV322},
	{323, migrateV322toV323},
	{324, migrateV323toV324},
	{325, migrateV324toV325},
	{326, migrateV325toV326},
	{327, migrateV326toV327},
	{328, migrateV327toV328},
	{329, migrateV328toV329},
	{330, migrateV329toV330},
	{331, migrateV330toV331},
	{332, migrateV331toV332},
	{333, migrateV332toV333},
	{334, migrateV333toV334},
	{335, migrateV334toV335},
	{336, migrateV335toV336},
	{337, migrateV336toV337},
	{338, migrateV337toV338},
	{339, migrateV338toV339},
	{340, migrateV339toV340},
	{341, migrateV340toV341},
	{342, migrateV341toV342},
	{343, migrateV342toV343},
	{344, migrateV343toV344},
	{345, migrateV344toV345},
	{346, migrateV345toV346},
	{347, migrateV346toV347},
	{348, migrateV347toV348},
	{349, migrateV348toV349},
	{350, migrateV349toV350},
	{351, migrateV350toV351},
	{352, migrateV351toV352},
	{353, migrateV352toV353},
	{354, migrateV353toV354},
	{355, migrateV354toV355},
	{356, migrateV355toV356},
	{357, migrateV356toV357},
	{358, migrateV357toV358},
	{359, migrateV358toV359},
	{360, migrateV359toV360},
	{361, migrateV360toV361},
	{362, migrateV361toV362},
	{363, migrateV362toV363},
	{364, migrateV363toV364},
	{365, migrateV364toV365},
	{366, migrateV365toV366},
	{367, migrateV366toV367},
	{368, migrateV367toV368},
	{369, migrateV368toV369},
	{370, migrateV369toV370},
	{371, migrateV370toV371},
	{372, migrateV371toV372},
	{373, migrateV372toV373},
	{374, migrateV373toV374},
	{375, migrateV374toV375},
	{376, migrateV375toV376},
	{377, migrateV376toV377},
	{378, migrateV377toV378},
	{379, migrateV378toV379},
	{380, migrateV379toV380},
	{381, migrateV380toV381},
	{382, migrateV381toV382},
	{383, migrateV382toV383},
	{384, migrateV383toV384},
	{385, migrateV384toV385},
	{386, migrateV385toV386},
	{387, migrateV386toV387},
	{388, migrateV387toV388},
	{389, migrateV388toV389},
	{390, migrateV389toV390},
	{391, migrateV390toV391},
	{392, migrateV391toV392},
	{393, migrateV392toV393},
	{394, migrateV393toV394},
	{395, migrateV394toV395},
	{396, migrateV395toV396},
	{397, migrateV396toV397},
	{398, migrateV397toV398},
	{399, migrateV398toV399},
	{400, migrateV399toV400},
	{401, migrateV400toV401},
	{402, migrateV401toV402},
	{403, migrateV402toV403},
	{404, migrateV403toV404},
	{405, migrateV404toV405},
	{406, migrateV405toV406},
	{407, migrateV406toV407},
	{408, migrateV407toV408},
	{409, migrateV408toV409},
	{410, migrateV409toV410},
	{411, migrateV410toV411},
}

// MigrationReporter carries optional callbacks that migrate() invokes as it
// applies the schema-migration chain, so a caller can surface progress to a
// human. agentd installs one at startup (see SetMigrationReporter) so the
// operator sees which migrations apply — and, crucially, which one FAILED —
// on the terminal before the daemon brings up its listeners. Ordinary CLI
// commands never install a reporter, so they migrate silently: this output is
// agentd-startup-only.
//
// A nil callback field is skipped. When the DB is already exactly at head,
// migrate() applies nothing and fires ONLY AlreadyCurrent — none of the
// Begin/Applying/Applied/Done bookends run — so a normal restart still emits a
// single "nothing to migrate" line instead of the earlier silence (which left
// an operator unable to tell a no-op restart from a migration that failed
// before it could report anything). A DB past this binary's head is refused
// before any callback fires because its storage representations may be newer
// than this binary's readers.
type MigrationReporter struct {
	// AlreadyCurrent fires once, INSTEAD of the whole Begin…Done sequence, when
	// migrate() finds the DB already exactly at head. version is the DB's actual
	// schema version and head is the version this binary knows (currentVersion),
	// passed so the consumer can report the no-op without importing the constant.
	// This is the only callback that fires on a no-op restart. A version greater
	// than head is an error and fires no reporter callback.
	AlreadyCurrent func(version, head int)
	// Begin fires once before the first migration runs, when there is work to
	// do. from is the DB's current schema version (0 for a brand-new DB), to
	// the head version being migrated to.
	Begin func(from, to int)
	// Applying fires just before the migration that advances the schema to
	// version runs.
	Applying func(version int)
	// Applied fires after that migration commits successfully.
	Applied func(version int)
	// Failed fires if a migration returns an error; the chain then aborts and
	// migrate() returns that error. err is the migration's error.
	Failed func(version int, err error)
	// Done fires once after the whole chain succeeds, with the head version
	// reached.
	Done func(to int)
	// Notice fires when a migration has something the operator must be TOLD,
	// not merely something that happened — today, data a migration deliberately
	// dropped. It may fire more than once per migration, and always between
	// that migration's Applying and Applied. It is a disclosure channel, not a
	// progress one: a migration that silently changes nothing an operator cares
	// about must not use it.
	//
	// This is the terminal half of a two-channel disclosure. The durable half
	// is whatever the migration itself persists (v163 writes a human_messages
	// row), because a startup line scrolls away and an operator who upgrades
	// unattended would otherwise never learn what was dropped.
	Notice func(version int, message string)
}

// migrationReporter is the process-wide reporter migrate() consults. nil (the
// default) means "migrate silently" — every CLI command. agentd sets it once
// at startup via SetMigrationReporter, before its first Open(). Written only
// at startup on the main goroutine before any concurrency, so it needs no
// lock (mirrors the other startup-resolved package vars).
var migrationReporter *MigrationReporter

// SetMigrationReporter installs (or, with nil, clears) the reporter migrate()
// calls as it applies schema migrations. Call it before the first Open(): the
// migration chain runs inside Open() the first time it finds an out-of-date
// DB, so a reporter installed after that open never fires. Intended for a
// single startup call from agentd; not safe to call concurrently with Open().
func SetMigrationReporter(r *MigrationReporter) {
	migrationReporter = r
}

// The report* helpers are nil-receiver- AND nil-field-safe so migrate() can
// call them unconditionally: a nil reporter (the CLI default) or an unset
// field is simply a no-op.

func (r *MigrationReporter) reportAlreadyCurrent(version, head int) {
	if r != nil && r.AlreadyCurrent != nil {
		r.AlreadyCurrent(version, head)
	}
}

func (r *MigrationReporter) reportBegin(from, to int) {
	if r != nil && r.Begin != nil {
		r.Begin(from, to)
	}
}

func (r *MigrationReporter) reportApplying(version int) {
	if r != nil && r.Applying != nil {
		r.Applying(version)
	}
}

func (r *MigrationReporter) reportApplied(version int) {
	if r != nil && r.Applied != nil {
		r.Applied(version)
	}
}

func (r *MigrationReporter) reportFailed(version int, err error) {
	if r != nil && r.Failed != nil {
		r.Failed(version, err)
	}
}

func (r *MigrationReporter) reportNotice(version int, message string) {
	if r != nil && r.Notice != nil {
		r.Notice(version, message)
	}
}

func (r *MigrationReporter) reportDone(to int) {
	if r != nil && r.Done != nil {
		r.Done(to)
	}
}
