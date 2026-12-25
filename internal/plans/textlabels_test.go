package plans

import "testing"

// labelSite is a label and the line of src/backend/commands/explain.c that writes it, at REL_13_STABLE to
// REL_18_STABLE in that order (0: the major does not write it).
type labelSite struct {
	label string
	lines [6]int
}

// textLabelSites are the labels explain's TEXT format writes before ': ' at the start of a line, each at the line of
// its text-format writer: an ExplainProperty* call outside a non-text branch (a call under 'if (es->format !=
// EXPLAIN_FORMAT_TEXT)' or in the 'else' of 'if (es->format == EXPLAIN_FORMAT_TEXT)' is not one), the label a show_*
// helper is called with, or a text branch's own appendStringInfo. 18's explain_format.c holds the writers alone, no
// label. 'Worker <n>' stands for 'Worker %d:  '.
var textLabelSites = []labelSite{
	{"Planning Time", [6]int{593, 631, 631, 626, 747, 625}},
	{"Execution Time", [6]int{634, 672, 672, 667, 792, 675}},
	{"Settings", [6]int{699, 737, 737, 732, 857, 740}},
	{"Query Identifier", [6]int{0, 615, 615, 798, 923, 814}},
	{"Query Text", [6]int{933, 968, 968, 979, 1168, 1059}},
	{"Query Parameters", [6]int{0, 0, 0, 1001, 1190, 1081}},
	{"Functions", [6]int{860, 895, 895, 906, 1032, 923}},
	{"Options", [6]int{863, 898, 898, 909, 1035, 926}},
	{"Timing", [6]int{873, 908, 908, 919, 1045, 936}},
	{"Inner Unique", [6]int{1678, 1724, 1727, 1763, 1952, 1941}},
	{"Heap Fetches", [6]int{1715, 1761, 1764, 1800, 1989, 1979}},
	{"Workers Planned", [6]int{1759, 1805, 1808, 1844, 2033, 2026}},
	{"Workers Launched", [6]int{1771, 1817, 1820, 1856, 2041, 2034}},
	{"Single Copy", [6]int{1776, 1822, 1825, 1861, 2046, 2039}},
	{"Output", [6]int{2187, 2248, 2259, 2295, 2476, 2485}},
	{"Filter", [6]int{1697, 1743, 1746, 1782, 1971, 1960}},
	{"Join Filter", [6]int{1878, 1941, 1944, 1980, 2161, 2156}},
	{"One-Time Filter", [6]int{1944, 2007, 2018, 2054, 2235, 2232}},
	{"Recheck Cond", [6]int{1724, 1770, 1773, 1809, 1998, 1990}},
	{"Index Cond", [6]int{1691, 1737, 1740, 1776, 1965, 1954}},
	{"TID Cond", [6]int{1850, 1896, 1899, 1935, 2116, 2111}},
	{"Hash Cond", [6]int{1902, 1965, 1968, 2004, 2185, 2180}},
	{"Merge Cond", [6]int{1889, 1952, 1955, 1991, 2172, 2167}},
	{"Order By", [6]int{1696, 1742, 1745, 1781, 1970, 1959}},
	{"Run Condition", [6]int{0, 0, 1993, 2029, 2210, 2202}},
	{"Function Call", [6]int{1818, 1864, 1867, 1903, 2084, 2077}},
	{"Table Function Call", [6]int{1832, 1878, 1881, 1917, 2098, 2091}},
	{"Conflict Filter", [6]int{3768, 3974, 4015, 4047, 4294, 4686}},
	{"Sort Key", [6]int{2270, 2331, 2342, 2378, 2559, 2568}},
	{"Group Key", [6]int{2388, 2449, 2460, 2496, 2677, 2686}},
	{"Hash Key", [6]int{2383, 2444, 2455, 2491, 2672, 2681}},
	{"Presorted Key", [6]int{2520, 2581, 2592, 2628, 2809, 2818}},
	{"Cache Key", [6]int{0, 3137, 3148, 3184, 3365, 3612}},
	{"Cache Mode", [6]int{0, 3139, 3150, 3186, 3367, 3613}},
	{"Sampling", [6]int{2626, 2687, 2698, 2734, 2915, 3054}},
	{"Sort Method", [6]int{2673, 2734, 2745, 2781, 2962, 3101}},
	{"Full-sort Groups", [6]int{2766, 2827, 2838, 2874, 3055, 3194}},
	{"Pre-sorted Groups", [6]int{2766, 2827, 2838, 2874, 3055, 3194}},
	{"Buckets", [6]int{3012, 3073, 3084, 3120, 3301, 3440}},
	{"Hits", [6]int{0, 3170, 3181, 3217, 3398, 3643}},
	{"Planned Partitions", [6]int{3071, 3276, 3287, 3322, 3503, 3748}},
	{"Batches", [6]int{3088, 3293, 3304, 3339, 3520, 3765}},
	{"Heap Blocks", [6]int{3170, 3375, 3386, 3421, 3602, 3909}},
	{"Rows Removed by Filter", [6]int{1699, 1745, 1748, 1784, 1973, 1962}},
	{"Rows Removed by Join Filter", [6]int{1880, 1943, 1946, 1982, 2163, 2158}},
	{"Rows Removed by Index Recheck", [6]int{1693, 1739, 1742, 1778, 1967, 1956}},
	{"Rows Removed by Conflict Filter", [6]int{3770, 3976, 4017, 4049, 4296, 4688}},
	{"Params Evaluated", [6]int{3252, 3457, 3468, 3503, 0, 0}},
	{"Buffers", [6]int{3318, 3523, 3537, 3572, 3764, 4107}},
	{"I/O Timings", [6]int{3373, 3578, 3592, 3627, 3819, 4162}},
	{"WAL", [6]int{3433, 3638, 3675, 3710, 3917, 4260}},
	{"Conflict Resolution", [6]int{3753, 3959, 4000, 4032, 4279, 4671}},
	{"Conflict Arbiter Indexes", [6]int{3763, 3969, 4010, 4042, 4289, 4681}},
	{"Tuples Inserted", [6]int{3787, 3993, 4034, 4066, 4313, 4705}},
	{"Conflicting Tuples", [6]int{3789, 3995, 4036, 4068, 4315, 4707}},
	{"Tuples", [6]int{0, 0, 4066, 4098, 4345, 4737}},
	{"Subplans Removed", [6]int{3827, 4033, 4121, 4153, 4400, 4792}},
	{"Worker <n>", [6]int{3971, 4177, 4265, 4297, 4544, 4936}},
	{"Serialization", [6]int{0, 0, 0, 0, 1124, 1015}},
	{"Memory", [6]int{0, 0, 0, 0, 3956, 4304}},
	{"Disabled", [6]int{0, 0, 0, 0, 0, 1878}},
	{"Index Searches", [6]int{0, 0, 0, 0, 0, 3885}},
	{"Storage", [6]int{0, 0, 0, 0, 0, 3004}},
	{"Window", [6]int{0, 0, 0, 0, 0, 2936}},
}

// nonTextLabelSites are the labels explain writes in its non-text branches alone (JSON, XML, YAML), each at the line
// of its first such writer: an ExplainProperty* call in a non-text branch, ExplainTargetRel's object tag and a grouping
// set's key-set group. Their values show in TEXT format only inside another line (a node line's ' on', ' using', join
// type and set operation word, the trigger line, the JIT 'Timing:' line, the hash, memoize, aggregate and buffers
// lines) or not at all.
var nonTextLabelSites = []labelSite{
	{"Actual Loops", [6]int{1592, 1638, 1641, 1677, 1866, 1853}},
	{"Actual Rows", [6]int{1591, 1637, 1640, 1676, 1865, 1852}},
	{"Actual Startup Time", [6]int{1586, 1632, 1635, 1671, 1860, 1847}},
	{"Actual Total Time", [6]int{1588, 1634, 1637, 1673, 1862, 1849}},
	{"Alias", [6]int{3633, 3839, 3875, 3907, 4154, 4502}},
	{"Async Capable", [6]int{0, 1439, 1442, 1475, 1664, 1650}},
	{"Average Sort Space Used", [6]int{2825, 2886, 2897, 2933, 3114, 3253}},
	{"Cache Evictions", [6]int{0, 3162, 3173, 3209, 3390, 3635}},
	{"Cache Hits", [6]int{0, 3160, 3171, 3207, 3388, 3633}},
	{"Cache Misses", [6]int{0, 3161, 3172, 3208, 3389, 3634}},
	{"Cache Overflows", [6]int{0, 3163, 3174, 3210, 3391, 3636}},
	{"Calls", [6]int{1000, 1035, 1035, 1068, 1257, 1148}},
	{"Command", [6]int{1522, 1568, 1571, 1607, 1796, 1785}},
	{"Constraint Name", [6]int{995, 1030, 1030, 1063, 1252, 1143}},
	{"Custom Plan Provider", [6]int{1393, 1437, 1440, 1473, 1662, 1648}},
	{"Deform", [6]int{0, 0, 0, 0, 1072, 963}},
	{"Deforming", [6]int{891, 926, 926, 937, 1064, 955}},
	{"Disk Usage", [6]int{3060, 3265, 3276, 3311, 3492, 3737}},
	{"Emission", [6]int{907, 942, 942, 953, 1086, 977}},
	{"Exact Heap Blocks", [6]int{3160, 3365, 3376, 3411, 3592, 3899}},
	{"Expressions", [6]int{890, 925, 925, 936, 1063, 954}},
	{"Format", [6]int{0, 0, 0, 0, 1148, 1039}},
	{"Generation", [6]int{898, 933, 933, 944, 0, 0}},
	{"Group Count", [6]int{2810, 2871, 2882, 2918, 3099, 3238}},
	{"HashAgg Batches", [6]int{3057, 3262, 3273, 3308, 3489, 3734}},
	{"Hash Batches", [6]int{3000, 3061, 3072, 3108, 3289, 3428}},
	{"Hash Buckets", [6]int{2996, 3057, 3068, 3104, 3285, 3424}},
	{"Index Name", [6]int{1446, 1492, 1495, 1528, 1717, 1703}},
	{"Inlining", [6]int{888, 923, 923, 934, 1061, 952}},
	{"I/O Read Time", [6]int{3410, 3615, 3646, 3681, 0, 0}},
	{"I/O Write Time", [6]int{3413, 3618, 3649, 3684, 0, 0}},
	{"Join Type", [6]int{1494, 1540, 1543, 1579, 1768, 1757}},
	{"Local Dirtied Blocks", [6]int{3400, 3605, 3636, 3671, 3872, 4215}},
	{"Local Hit Blocks", [6]int{3396, 3601, 3632, 3667, 3868, 4211}},
	{"Local I/O Read Time", [6]int{0, 0, 0, 0, 3888, 4231}},
	{"Local I/O Write Time", [6]int{0, 0, 0, 0, 3891, 4234}},
	{"Local Read Blocks", [6]int{3398, 3603, 3634, 3669, 3870, 4213}},
	{"Local Written Blocks", [6]int{3402, 3607, 3638, 3673, 3874, 4217}},
	{"Lossy Heap Blocks", [6]int{3162, 3367, 3378, 3413, 3594, 3901}},
	{"Maximum Storage", [6]int{0, 0, 0, 0, 0, 2998}},
	{"Memory Allocated", [6]int{0, 0, 0, 0, 3963, 4311}},
	{"Memory Used", [6]int{0, 0, 0, 0, 3962, 4310}},
	{"Node Type", [6]int{1381, 1425, 1428, 1461, 1650, 1636}},
	{"Operation", [6]int{1387, 1431, 1434, 1467, 1656, 1642}},
	{"Optimization", [6]int{889, 924, 924, 935, 1062, 953}},
	{"Original Hash Batches", [6]int{3002, 3063, 3074, 3110, 3291, 3430}},
	{"Original Hash Buckets", [6]int{2998, 3059, 3070, 3106, 3287, 3426}},
	{"Output Volume", [6]int{0, 0, 0, 0, 1146, 1037}},
	{"Parallel Aware", [6]int{1394, 1438, 1441, 1474, 1663, 1649}},
	{"Parent Relationship", [6]int{1389, 1433, 1436, 1469, 1658, 1644}},
	{"Partial Mode", [6]int{1385, 1429, 1432, 1465, 1654, 1640}},
	{"Peak Memory Usage", [6]int{3004, 3065, 3076, 3112, 3293, 3432}},
	{"Peak Sort Space Used", [6]int{2826, 2887, 2898, 2934, 3115, 3254}},
	{"Plan Rows", [6]int{1543, 1589, 1592, 1628, 1817, 1806}},
	{"Plan Width", [6]int{1545, 1591, 1594, 1630, 1819, 1808}},
	{"Relation", [6]int{996, 1031, 1031, 1064, 1253, 1144}},
	{"Repeatable Seed", [6]int{2644, 2705, 2716, 2752, 2933, 3072}},
	{"Sampling Method", [6]int{2641, 2702, 2713, 2749, 2930, 3069}},
	{"Sampling Parameters", [6]int{2642, 2703, 2714, 2750, 2931, 3070}},
	{"Scan Direction", [6]int{3492, 3697, 3734, 3766, 3998, 4346}},
	{"Schema", [6]int{3632, 3838, 3874, 3906, 4153, 4501}},
	{"Shared Dirtied Blocks", [6]int{3392, 3597, 3628, 3663, 3864, 4207}},
	{"Shared Hit Blocks", [6]int{3388, 3593, 3624, 3659, 3860, 4203}},
	{"Shared I/O Read Time", [6]int{0, 0, 0, 0, 3882, 4225}},
	{"Shared I/O Write Time", [6]int{0, 0, 0, 0, 3885, 4228}},
	{"Shared Read Blocks", [6]int{3390, 3595, 3626, 3661, 3862, 4205}},
	{"Shared Written Blocks", [6]int{3394, 3599, 3630, 3665, 3866, 4209}},
	{"Sort Methods Used", [6]int{2812, 2873, 2884, 2920, 3101, 3240}},
	{"Sort Space Type", [6]int{2680, 2741, 2752, 2788, 2969, 3108}},
	{"Sort Space Used", [6]int{2679, 2740, 2751, 2787, 2968, 3107}},
	{"Startup Cost", [6]int{1539, 1585, 1588, 1624, 1813, 1802}},
	{"Strategy", [6]int{1383, 1427, 1430, 1463, 1652, 1638}},
	{"Subplan Name", [6]int{1391, 1435, 1438, 1471, 1660, 1646}},
	{"Temp I/O Read Time", [6]int{0, 0, 3652, 3687, 3894, 4237}},
	{"Temp I/O Write Time", [6]int{0, 0, 3655, 3690, 3897, 4240}},
	{"Temp Read Blocks", [6]int{3404, 3609, 3640, 3675, 3876, 4219}},
	{"Temp Written Blocks", [6]int{3406, 3611, 3642, 3677, 3878, 4221}},
	{"Time", [6]int{998, 1033, 1033, 1066, 1143, 1034}},
	{"Total", [6]int{910, 945, 945, 956, 1075, 966}},
	{"Total Cost", [6]int{1541, 1587, 1590, 1626, 1815, 1804}},
	{"Trigger Name", [6]int{993, 1028, 1028, 1061, 1250, 1141}},
	{"Tuples Deleted", [6]int{0, 0, 4082, 4114, 4361, 4753}},
	{"Tuples Skipped", [6]int{0, 0, 4083, 4115, 4362, 4754}},
	{"Tuples Updated", [6]int{0, 0, 4081, 4113, 4360, 4752}},
	{"WAL Buffers Full", [6]int{0, 0, 0, 0, 0, 4285}},
	{"WAL Bytes", [6]int{3453, 3658, 3695, 3730, 3937, 4283}},
	{"WAL FPI", [6]int{3451, 3656, 3693, 3728, 3935, 4281}},
	{"WAL Records", [6]int{3449, 3654, 3691, 3726, 3933, 4279}},
	{"Worker Number", [6]int{3948, 4154, 4242, 4274, 4521, 4913}},
	{"Relation Name", [6]int{3552, 3758, 3795, 3827, 4059, 4407}},
	{"Function Name", [6]int{3582, 3788, 3824, 3856, 4088, 4436}},
	{"Table Function Name", [6]int{3588, 3794, 3830, 3862, 4108, 4456}},
	{"CTE Name", [6]int{3598, 3804, 3840, 3872, 4119, 4467}},
	{"Tuplestore Name", [6]int{3603, 3809, 3845, 3877, 4124, 4472}},
	{"Group Keys", [6]int{2389, 2450, 2461, 2497, 2678, 2687}},
	{"Hash Keys", [6]int{2384, 2445, 2456, 2492, 2673, 2682}},
}

// The parser's label list is the table's text labels, no more and no fewer, and no non-text label is on it.
func TestTextLabelsAreExplainsTextFormat(t *testing.T) {
	listed := map[string]bool{}
	for _, s := range textLabelSites {
		if s.lines == [6]int{} {
			t.Errorf("%q: no major writes it", s.label)
		}
		label := s.label
		if label == "Worker <n>" {
			for _, w := range []string{"Worker 0", "Worker 7", "Worker 12"} {
				if !TextLabel(w) {
					t.Errorf("TextLabel(%q) = false", w)
				}
			}
			continue
		}
		listed[label] = true
		if !TextLabel(label) {
			t.Errorf("TextLabel(%q) = false: explain's text format writes it", label)
		}
	}
	for label := range textLabels {
		if !listed[label] {
			t.Errorf("textLabels holds %q, which no text-format writer in the table writes", label)
		}
	}
	for _, s := range nonTextLabelSites {
		if s.lines == [6]int{} {
			t.Errorf("%q: no major writes it", s.label)
		}
		if TextLabel(s.label) {
			t.Errorf("TextLabel(%q) = true: explain writes it in its non-text branches alone", s.label)
		}
	}
	for _, l := range []string{"Worker", "Worker ", "Worker x", "Worker 1a", "worker 1"} {
		if TextLabel(l) {
			t.Errorf("TextLabel(%q) = true", l)
		}
	}
}

// A kept label on the text list has a form KeptTextValue reads: parseProp makes no kept member of a later line
// that only opens like one.
func TestKeptTextLabelsHaveAForm(t *testing.T) {
	for label := range textLabels {
		if KeepKey(label) && keptTextForms[label] == nil {
			t.Errorf("%q is kept and a text label, with no form in keptTextForms", label)
		}
	}
}
