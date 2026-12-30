package render_test

import (
	"strings"
	"testing"

	"github.com/youthesame/elport/internal/render"
)

func TestMarkdownToHTMLPreservesMathFiguresTablesAndStrikethrough(t *testing.T) {

	md := strings.Join([]string{
		"# Title",
		"",
		"Inline $a*b*c$, $\\{x\\}$, $a < b & c$, \\(u_1 + v_2\\), and price \\$100 to \\$200.",
		"",
		"$$",
		"\\begin{aligned}",
		"x &= a*b \\\\",
		"y &< c",
		"\\end{aligned}",
		"$$",
		"",
		"~~removed~~ and <sub>2</sub> and <sup>3</sup>.",
		"",
		"- [x] Done",
		"- [ ] Todo",
		"",
		"| Left | Right |",
		"| :--- | ---: |",
		"| 1 | 2 |",
		"",
		`<figure><img src="https://e.example/app/download.php?f=a%2Fb&name=fig.png&storage=1" width="80%"><figcaption>Fig 1</figcaption></figure>`,
		"",
		"`$a*b*$`",
		"",
	}, "\n")

	got, err := render.MarkdownToHTML(md)
	if err != nil {
		t.Fatalf("MarkdownToHTML: %v", err)
	}

	checks := []struct {
		desc string
		want string
	}{
		{"inline star math", "$a*b*c$"},
		{"inline braces math", `$\{x\}$`},
		{"inline lt/amp escaped", "$a &lt; b &amp; c$"},
		{"inline paren math", `\(u_1 + v_2\)`},
		{"escaped dollars", `\$100 to \$200`},
		{"display math", `x &amp;= a*b \\`},
		{"display math lt", `y &amp;&lt; c`},
		{"strikethrough s tag", "<s>removed</s>"},
		{"sub and sup", "<sub>2</sub> and <sup>3</sup>"},
		{"tasklist literal checked", "<li>[x] Done</li>"},
		{"tasklist literal unchecked", "<li>[ ] Todo</li>"},
		{"table align via style", `style="text-align:right"`},
		{"figure preserved", `<figure><img src="https://e.example/app/download.php?f=a%2Fb&name=fig.png&storage=1" width="80%"><figcaption>Fig 1</figcaption></figure>`},
		{"code span untouched", "<code>$a*b*$</code>"},
	}
	for _, c := range checks {
		if !strings.Contains(got, c.want) {
			t.Errorf("missing %s (%q) in:\n%s", c.desc, c.want, got)
		}
	}

	nested, err := render.MarkdownToHTML(`$\text{an inline $a*b*c$ expression} + x$` + "\n")
	if err != nil {
		t.Fatalf("MarkdownToHTML nested braces: %v", err)
	}
	if !strings.Contains(nested, `$\text{an inline $a*b*c$ expression} + x$`) || strings.Contains(nested, "<em>") {
		t.Errorf("nested TeX brace group mangled: %q", nested)
	}

	dollarImg, err := render.MarkdownToHTML("![photo](https://e.example/plot$2025$.png)\n")
	if err != nil {
		t.Fatalf("MarkdownToHTML dollar URL: %v", err)
	}
	if !strings.Contains(dollarImg, `src="https://e.example/plot$2025$.png"`) {
		t.Errorf("dollar URL mangled: %q", dollarImg)
	}
	if strings.Contains(got, "<del>") {
		t.Errorf("must not emit <del> (stripped by eLabFTW 6.x Filter::body):\n%s", got)
	}
	if strings.Contains(got, "<input") {
		t.Errorf("must not emit <input> checkbox (stripped by eLabFTW 6.x Filter::body):\n%s", got)
	}
	if strings.Contains(got, "align=") {
		t.Errorf("must not emit table align= attribute (stripped by eLabFTW 6.x Filter::body):\n%s", got)
	}
}

func TestMarkdownToHTMLFencedCodeBlocks(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "backtick_with_language",
			md:   "```python\nprint(1)\n```\n",
			want: "<pre class=\"language-python\"><code>print(1)\n</code></pre>\n",
		},
		{
			name: "backtick_without_language",
			md:   "```\nplain\n```\n",
			want: "<pre><code>plain\n</code></pre>\n",
		},
		{
			name: "backtick_whitespace_only_info",
			md:   "```   \nplain\n```\n",
			want: "<pre><code>plain\n</code></pre>\n",
		},
		{
			name: "tilde_with_language",
			md:   "~~~bash\necho hi\n~~~\n",
			want: "<pre class=\"language-bash\"><code>echo hi\n</code></pre>\n",
		},
		{
			name: "escaped_language_extra_meta_and_code_escaping",
			md:   "```py&quot;a&amp;b extra meta\n    if x < 1 && y > 0:\n        print(\"ok\")\n```\n",
			want: "<pre class=\"language-py&quot;a&amp;b\"><code>    if x &lt; 1 &amp;&amp; y &gt; 0:\n        print(&quot;ok&quot;)\n</code></pre>\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := render.MarkdownToHTML(tc.md)
			if err != nil {
				t.Fatalf("MarkdownToHTML: %v", err)
			}
			if got != tc.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestCanonHTMLAbsorbsHarmlessNoiseAndPreservesSemanticChanges(t *testing.T) {

	a := "<!-- comment --><table>\n<thead>\n<tr><th style=\"text-align: right\">A</th><th colspan=\"2\">B</th></tr>\n</thead>\n<tbody>\n<tr><td rowspan=\"2\">1</td><td>2</td></tr>\n</tbody>\n</table><p>Hello\nworld</p><img width=\"80%\" src=\"app/download.php?f=a\" alt=\"old\">"
	b := `<table><tr><th style="text-align:right;">A</th><th colspan="2">B</th></tr><tr><td rowspan="2">1</td><td>2</td></tr></table><p>Hello world</p><img alt="download.php" src="app/download.php?f=a" width="80%">`

	ca := render.CanonHTML(a)
	cb := render.CanonHTML(b)
	if ca != cb {
		t.Fatalf("expected identical canonical HTML:\n--- A ---\n%s--- B ---\n%s", ca, cb)
	}

	pre1 := "<pre class=\"language-python\"><code>def f():\n    return 1\n</code></pre>"
	pre2 := "<pre class=\"language-python\"><code>def f():\n  return 1\n</code></pre>"
	if render.CanonHTML(pre1) == render.CanonHTML(pre2) {
		t.Errorf("CanonHTML must preserve whitespace inside <pre>/<code>")
	}

	if render.CanonHTML(`<img src="x" width="80%">`) == render.CanonHTML(`<img src="x" width="50%">`) {
		t.Error("width change must remain visible in CanonHTML")
	}
	if render.CanonHTML(`<a href="a">x</a>`) == render.CanonHTML(`<a href="b">x</a>`) {
		t.Error("href change must remain visible in CanonHTML")
	}
	if render.CanonHTML(`<table><tr><td colspan="2">x</td></tr></table>`) == render.CanonHTML(`<table><tr><td colspan="3">x</td></tr></table>`) {
		t.Error("colspan change must remain visible in CanonHTML")
	}
	if render.CanonHTML(`<p><b>a</b> <i>b</i></p>`) == render.CanonHTML(`<p><b>a</b><i>b</i></p>`) {
		t.Error("inline whitespace between elements must remain visible in CanonHTML")
	}
	if render.CanonHTML(`<p>foo<b> bar</b></p>`) == render.CanonHTML(`<p>foo<b>bar</b></p>`) {
		t.Error("leading inline space inside inline element must remain visible in CanonHTML")
	}
	if render.CanonHTML(`<img src="x" style="width:50%;width:80%">`) == render.CanonHTML(`<img src="x" style="width:80%;width:50%">`) {
		t.Error("CSS declaration order change must remain visible in CanonHTML")
	}
}

func FuzzMarkdownToHTMLAndCanon(f *testing.F) {
	f.Add("# h\n\n$a*b*$ \\$10 ~~x~~\n")
	f.Add("<figure><img src=\"a.png\" width=\"80%\"></figure>\n")
	f.Fuzz(func(t *testing.T, md string) {
		out, err := render.MarkdownToHTML(md)
		if err != nil {
			t.Fatalf("MarkdownToHTML: %v", err)
		}
		_ = render.CanonHTML(out)
	})
}

func TestMarkdownToHTMLMathEntitiesItalicAndLangAliases(t *testing.T) {
	md := strings.Join([]string{
		"Math $&varepsilon; + &#949; + &#x3b5;$ and $a &notin b$ and $x & y$ and $a < b > c$.",
		"",
		"Raw <i>italic</i> and `<i>code</i>` and <!-- <i>comment</i> -->.",
		"",
		"```sh",
		"echo hi",
		"```",
		"",
		"```yml",
		"a: 1",
		"```",
		"",
		"```py",
		"x = 1",
		"```",
		"",
		"```ts",
		"const x = 1",
		"```",
		"",
		"```c++",
		"int x = 1;",
		"```",
		"",
		"```golang",
		"var x = 1",
		"```",
	}, "\n") + "\n"

	got, err := render.MarkdownToHTML(md)
	if err != nil {
		t.Fatalf("MarkdownToHTML: %v", err)
	}
	for _, want := range []string{
		"$&varepsilon; + &#949; + &#x3b5;$",
		"$a &amp;notin b$",
		"$x &amp; y$",
		"$a &lt; b &gt; c$",
		"Raw <em>italic</em>",
		"<code>&lt;i&gt;code&lt;/i&gt;</code>",
		"<!-- <i>comment</i> -->",
		`class="language-bash"`,
		`class="language-yaml"`,
		`class="language-python"`,
		`class="language-javascript"`,
		`class="language-cpp"`,
		`class="language-go"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "&amp;varepsilon;") || strings.Contains(got, "&amp;#949;") || strings.Contains(got, "&amp;#x3b5;") {
		t.Errorf("HTML character reference in math was double-escaped:\n%s", got)
	}
}

func TestEquivHTMLNormalizationsAndStrictness(t *testing.T) {
	base := "https://elab.example"
	if !render.EquivHTML(
		`<p><a href="https://elab.example/app/download.php?f=a%2Fb.png&amp;name=b.png&amp;storage=1">link</a></p>`,
		`<p><a href="app/download.php?storage=1&amp;name=b.png&amp;f=a%2Fb.png" target="_blank" rel="noopener noreferrer">link</a></p>`,
		base,
	) {
		t.Error("expected same-host download URL with reordered query and target/rel noise to be equivalent")
	}
	if !render.EquivHTML(
		`<p><a href="https://elab.example/experiments.php?mode=view&amp;id=12#s1">exp</a></p>`,
		`<p><a href="experiments.php?id=12&amp;mode=view#s1">exp</a></p>`,
		base,
	) {
		t.Error("expected same-host entity URL relative vs absolute to be equivalent")
	}
	if !render.EquivHTML(
		"<table>\n<thead>\n<tr>\n<th>A</th>\n<th>B</th>\n</tr>\n</thead>\n<tfoot><tr><td>f1</td><td>f2</td></tr></tfoot>\n</table>",
		"<table><tr><th>A</th><th>B</th></tr><tr><td>f1</td><td>f2</td></tr></table>",
		base,
	) {
		t.Error("expected table wrappers and inter-cell whitespace to be equivalent")
	}
	if !render.EquivHTML("<p>line1<br>\nline2</p>", "<p>line1<br>line2</p>", base) {
		t.Error("expected single newline after <br> to be equivalent")
	}
	if render.EquivHTML("<p>$$x % comment\n+ y$$</p>", "<p>$$x % comment + y$$</p>", base) {
		t.Error("must NEVER collapse newlines inside display math")
	}
	if render.EquivHTML("<p>$a % c\nb$</p>", "<p>$a % c b$</p>", base) {
		t.Error("must NEVER collapse newlines inside inline math")
	}
	if render.EquivHTML(`<p id="a">hi</p>`, `<p>hi</p>`, base) {
		t.Error("must NEVER strip id attribute in EquivHTML")
	}
	if render.EquivHTML(`<p class="lead">hi</p>`, `<p>hi</p>`, base) {
		t.Error("must NEVER strip class attribute in EquivHTML")
	}
	if render.EquivHTML(`<p style="color:red;">hi</p>`, `<p>hi</p>`, base) {
		t.Error("must NEVER strip style attribute in EquivHTML")
	}
}

func TestHTMLToMarkdownThreeTiersAndSecurity(t *testing.T) {
	base := "https://elab.example"
	cases := []struct {
		name     string
		htmlIn   string
		mustHave []string
		mustLack []string
	}{
		{
			name: "tier1_pure_markdown",
			htmlIn: "<h1>Title</h1>\n" +
				"<p>Hello <strong>bold</strong>, <em>em</em>, <s>del</s>, <code>x</code>, <a href=\"https://example.org\" target=\"_blank\" rel=\"noopener\">site</a>, <img src=\"app/download.php?f=a/b&amp;name=b.png&amp;storage=1\" alt=\"fig\"></p>\n" +
				"<blockquote><p>quoted</p></blockquote>\n" +
				"<ul><li>one</li><li>two</li></ul>\n" +
				"<ol><li>first</li><li>second</li></ol>\n" +
				"<pre class=\"language-python\"><code>print(1)\n</code></pre>\n" +
				"<hr>\n" +
				"<table><thead><tr><th style=\"text-align:left;\">A</th><th style=\"text-align:right;\">B</th></tr></thead><tbody><tr><td style=\"text-align:left;\">1</td><td style=\"text-align:right;\">2</td></tr></tbody></table>\n",
			mustHave: []string{"# Title", "**bold**", "*em*", "~~del~~", "`x`", "[site](https://example.org)", "![fig](app/download.php?f=a/b&name=b.png&storage=1)", "> quoted", "- one", "1. first", "```python", "---", "| A | B |", "| :--- | ---: |"},
		},
		{
			name:     "tier2_sub_sup_cjk_span_and_table_br",
			htmlIn:   "<p>Add H<sub>2</sub>O and x<sup>2</sup></p>\n<p><strong>「重要」</strong>です</p>\n<p><span style=\"color:red;\">■</span> series</p>\n<table><tr><th>A</th><th>B</th></tr><tr><td>1<br>2</td><td>3</td></tr></table>\n",
			mustHave: []string{"Add H<sub>2</sub>O and x<sup>2</sup>", "<strong>「重要」</strong>です", `<span style="color:red;">■</span> series`, "| 1<br>2 | 3 |"},
		},
		{
			name:     "tier3_figure_with_blank_lines_in_pre",
			htmlIn:   "<figure><pre>a\n\nb\n\n\nc</pre><figcaption>Code</figcaption></figure>\n",
			mustHave: []string{"<figure>", "&#10;", "</figure>"},
			mustLack: []string{"\n\n"},
		},
		{
			name:     "tier3_security_encodes_brackets_and_backticks",
			htmlIn:   "<figure><figcaption>[x](secret.csv)</figcaption></figure>\n<p style=\"color:red;\">![x](secret.csv)</p>\n<p style=\"color:red;\">[doc](../other/report.md)</p>\n",
			mustHave: []string{"&#91;x](secret.csv)", "!&#91;x](secret.csv)", "&#91;doc](../other/report.md)"},
			mustLack: []string{"[x](secret.csv)", "[doc](../other/report.md)"},
		},
		{
			name:     "adjacent_lists_do_not_merge",
			htmlIn:   "<ul><li>a</li></ul>\n<ul><li>b</li></ul>\n",
			mustHave: []string{"- a", "<ul>"},
		},
		{
			name:     "bare_text_with_markdown_and_url",
			htmlIn:   "v1 ![a](https://elab.example/app/download.php?f=ab%2F100-fig.png&name=fig.png&storage=1)\n",
			mustHave: []string{"v1"},
			mustLack: []string{"<a href="},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md, err := render.HTMLToMarkdown(tc.htmlIn, base)
			if err != nil {
				t.Fatalf("HTMLToMarkdown failed: %v", err)
			}
			for _, w := range tc.mustHave {
				if !strings.Contains(md, w) {
					t.Errorf("missing %q in:\n%s", w, md)
				}
			}
			for _, b := range tc.mustLack {
				if strings.Contains(md, b) {
					t.Errorf("unexpected %q in:\n%s", b, md)
				}
			}
			roundTrip, err := render.MarkdownToHTML(md)
			if err != nil {
				t.Fatalf("MarkdownToHTML(roundTrip): %v", err)
			}
			if !render.EquivHTML(roundTrip, tc.htmlIn, base) {
				t.Fatalf("round-trip mismatch:\n--- MD ---\n%s\n--- GOT ---\n%s\n--- WANT ---\n%s", md, render.CanonHTMLWithBase(roundTrip, base), render.CanonHTMLWithBase(tc.htmlIn, base))
			}
		})
	}
}

func applyOutgoing(s string, toOutgoing func(string) string) string {
	if toOutgoing == nil {
		return s
	}
	return toOutgoing(s)
}

func htmlToMarkdownPreserving(
	localBase string,
	remoteBaseHTML string,
	remoteHTML string,
	baseURL string,
	toOutgoing func(string) string,
	localizeBlock func(string) (string, error),
) (render.PreserveResult, error) {
	out := applyOutgoing(localBase, toOutgoing)
	fullOutgoing := ""
	fullLocalized := ""
	if strings.TrimSpace(remoteHTML) != "" {
		var err error
		fullOutgoing, err = render.HTMLToMarkdown(remoteHTML, baseURL)
		if err != nil {
			return render.PreserveResult{}, err
		}
		fullLocalized = fullOutgoing
		if localizeBlock != nil && fullOutgoing != "" {
			fullLocalized, err = localizeBlock(fullOutgoing)
			if err != nil {
				return render.PreserveResult{}, err
			}
		}
	}
	return render.HTMLToMarkdownPreservingBases(render.PreserveInput{
		LocalBase:       localBase,
		OutgoingBase:    out,
		CurrentOutgoing: out,
		RemoteBaseHTML:  remoteBaseHTML,
		RemoteHTML:      remoteHTML,
		BaseURL:         baseURL,
		LocalizeBlock:   localizeBlock,
		FullLocalized:   fullLocalized,
		FullOutgoing:    fullOutgoing,
	})
}

func TestHTMLToMarkdownPreservingChangedBlocksAndLossyConflicts(t *testing.T) {
	base := "https://elab.example"
	localBase := strings.Join([]string{
		"# Title",
		"",
		"<!-- keep this comment -->",
		"See [plot](figs/b.png) for details.",
		"",
		"Result: 42.",
	}, "\n") + "\n"
	toOut := func(s string) string {
		return strings.ReplaceAll(s, "figs/b.png", base+"/app/download.php?f=ab%2F1-b.png&name=b.png&storage=1")
	}
	remoteBaseHTML, err := render.MarkdownToHTML(toOut(localBase))
	if err != nil {
		t.Fatal(err)
	}
	remoteEditedOther := strings.Replace(remoteBaseHTML, "<p>Result: 42.</p>", "<p>Result: 43.</p>", 1)

	res, err := htmlToMarkdownPreserving(localBase, remoteBaseHTML, remoteEditedOther, base, toOut, nil)
	if err != nil {
		t.Fatalf("htmlToMarkdownPreserving: %v", err)
	}
	if res.LossyConflict {
		t.Fatalf("editing an unrelated block must not flag LossyConflict")
	}
	if !strings.Contains(res.Body, "<!-- keep this comment -->") || !strings.Contains(res.Body, "[plot](figs/b.png)") || !strings.Contains(res.Body, "Result: 43.") {
		t.Fatalf("unexpected preserved body:\n%s", res.Body)
	}

	remoteEditedCommented := strings.Replace(remoteBaseHTML, "for details.", "for updated details.", 1)
	resComment, err := htmlToMarkdownPreserving(localBase, remoteBaseHTML, remoteEditedCommented, base, toOut, nil)
	if err != nil {
		t.Fatalf("htmlToMarkdownPreserving (commented block): %v", err)
	}
	if !resComment.LossyConflict {
		t.Fatalf("modifying a block carrying a local HTML comment must flag LossyConflict")
	}

	lossyLocal := "<p id=\"intro\">Hello</p>\n\nTail\n"
	strippedBase := "<p>Hello</p>\n<p>Tail</p>\n"
	editedTail := "<p>Hello</p>\n<p>Tail 2</p>\n"
	resUnchangedLossy, err := htmlToMarkdownPreserving(lossyLocal, strippedBase, editedTail, base, nil, nil)
	if err != nil {
		t.Fatalf("htmlToMarkdownPreserving (unchanged lossy block): %v", err)
	}
	if resUnchangedLossy.LossyConflict || !strings.Contains(resUnchangedLossy.Body, `<p id="intro">Hello</p>`) {
		t.Fatalf("unchanged lossy block should be kept verbatim without conflict: %+v", resUnchangedLossy)
	}

	editedLossy := "<p>Hello Web</p>\n<p>Tail</p>\n"
	resEditedLossy, err := htmlToMarkdownPreserving(lossyLocal, strippedBase, editedLossy, base, nil, nil)
	if err != nil {
		t.Fatalf("htmlToMarkdownPreserving (edited lossy block): %v", err)
	}
	if !resEditedLossy.LossyConflict {
		t.Fatalf("modifying a block with server-stripped local attributes must flag LossyConflict")
	}
}

func TestHTMLToMarkdownPreservingGaplessChunksAndWholeDocVerify(t *testing.T) {
	base := "https://elab.example"
	cases := []struct {
		name      string
		localBase string
		wantKept  []string
	}{
		{
			name:      "multiline_html_comment",
			localBase: "<!-- TODO\nsecond line\n-->\n\nFirst para.\n\nTail para.\n",
			wantKept:  []string{"<!-- TODO\nsecond line\n-->", "First para.", "Tail edited."},
		},
		{
			name:      "setext_headings",
			localBase: "Main Title\n==========\n\nSub Title\n---------\n\nTail para.\n",
			wantKept:  []string{"Main Title\n==========", "Sub Title\n---------", "Tail edited."},
		},
		{
			name:      "multiple_reference_link_defs",
			localBase: "[1]: https://one.example\n[2]: https://two.example\n\nSee [a][1] and [b][2].\n\nTail para.\n",
			wantKept:  []string{"[1]: https://one.example", "[2]: https://two.example", "See [a][1] and [b][2].", "Tail edited."},
		},
		{
			name:      "fenced_code_inside_list_and_blockquote",
			localBase: "- item\n  ```python\n  x = 1\n  ```\n\n> ```bash\n> echo hi\n> ```\n\nTail para.\n",
			wantKept:  []string{"- item\n  ```python\n  x = 1\n  ```", "> ```bash\n> echo hi\n> ```", "Tail edited."},
		},
		{
			name:      "raw_pre_block",
			localBase: "<pre>\nhello\n</pre>\n\nTail para.\n",
			wantKept:  []string{"<pre>\nhello\n</pre>", "Tail edited."},
		},
		{
			name:      "header_only_table",
			localBase: "| A | B |\n| --- | --- |\n\nTail para.\n",
			wantKept:  []string{"| A | B |\n| --- | --- |", "Tail edited."},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			remoteBaseHTML, err := render.MarkdownToHTML(tc.localBase)
			if err != nil {
				t.Fatalf("MarkdownToHTML: %v", err)
			}
			remoteEdited := strings.Replace(remoteBaseHTML, "<p>Tail para.</p>", "<p>Tail edited.</p>", 1)
			res, err := htmlToMarkdownPreserving(tc.localBase, remoteBaseHTML, remoteEdited, base, nil, nil)
			if err != nil {
				t.Fatalf("htmlToMarkdownPreserving: %v", err)
			}
			if res.LossyConflict {
				t.Fatalf("unexpected LossyConflict for %s:\n%s", tc.name, res.Body)
			}
			for _, w := range tc.wantKept {
				if !strings.Contains(res.Body, w) {
					t.Errorf("missing %q in preserved body:\n%s", w, res.Body)
				}
			}
			rt, err := render.MarkdownToHTML(res.Body)
			if err != nil {
				t.Fatalf("MarkdownToHTML(preserved): %v", err)
			}
			if !render.EquivHTML(rt, remoteEdited, base) {
				t.Fatalf("preserved output round-trip mismatch:\n--- MD ---\n%s\n--- GOT ---\n%s\n--- WANT ---\n%s", res.Body, render.CanonHTMLWithBase(rt, base), render.CanonHTMLWithBase(remoteEdited, base))
			}
		})
	}

	t.Run("adjacent_lists_no_fusion", func(t *testing.T) {
		localBase := "- a\n\nTail.\n"
		remoteBaseHTML, err := render.MarkdownToHTML(localBase)
		if err != nil {
			t.Fatal(err)
		}
		remoteEdited := "<ul><li>a</li></ul>\n<ul><li>b</li></ul>\n<p>Tail.</p>\n"
		res, err := htmlToMarkdownPreserving(localBase, remoteBaseHTML, remoteEdited, base, nil, nil)
		if err != nil {
			t.Fatalf("htmlToMarkdownPreserving: %v", err)
		}
		if res.LossyConflict {
			t.Fatalf("expected clean preservation with raw HTML second list, got LossyConflict")
		}
		rt, err := render.MarkdownToHTML(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !render.EquivHTML(rt, remoteEdited, base) {
			t.Fatalf("adjacent lists fused:\n--- MD ---\n%s\n--- GOT ---\n%s", res.Body, render.CanonHTMLWithBase(rt, base))
		}
	})

	t.Run("unclosed_comment_triggers_lossy_conflict", func(t *testing.T) {
		localBase := "First.\n\nSecond.\n<!-- unclosed"
		remoteBaseHTML := "<p>First.</p>\n<p>Second.</p>\n"
		remoteEdited := "<p>First.</p>\n<p>Second.</p>\n<p>Third.</p>\n"
		res, err := htmlToMarkdownPreserving(localBase, remoteBaseHTML, remoteEdited, base, nil, nil)
		if err != nil {
			t.Fatalf("htmlToMarkdownPreserving: %v", err)
		}
		if !res.LossyConflict {
			t.Fatalf("expected LossyConflict when unclosed comment would swallow following block, got:\n%s", res.Body)
		}
	})

	t.Run("dropped_ref_definition_triggers_lossy_conflict", func(t *testing.T) {
		localBase := "See [a][1].\n\nSecond.\n\n[1]: https://one.example\n"
		remoteBaseHTML, err := render.MarkdownToHTML(localBase)
		if err != nil {
			t.Fatal(err)
		}
		remoteEdited := strings.Replace(remoteBaseHTML, "<p>Second.</p>", "<p>Second edited.</p>", 1)
		res, err := htmlToMarkdownPreserving(localBase, remoteBaseHTML, remoteEdited, base, nil, nil)
		if err != nil {
			t.Fatalf("htmlToMarkdownPreserving: %v", err)
		}
		if !res.LossyConflict {
			t.Fatalf("expected LossyConflict when edited block drops reference link definition used by untouched block, got:\n%s", res.Body)
		}
	})
}

func TestHTMLToMarkdownCrossBlockMathAndPreLeadingNewlines(t *testing.T) {
	base := "https://elab.example"
	cases := []struct {
		name   string
		htmlIn string
	}{
		{"cross_block_double_dollar", "<p>$$</p><p>a_1</p><p>$$</p>"},
		{"cross_block_bracket_math", "<p>\\[</p><p>a_1</p><p>\\]</p>"},
		{"pre_double_leading_newline", "<pre>\n\na</pre>"},
		{"pre_triple_leading_newline", "<pre>\n\n\na</pre>"},
		{"figure_pre_leading_newline", "<figure><pre>\n\na</pre><figcaption>cap</figcaption></figure>"},
		{"tbody_with_style_preserved", "<table><tbody style=\"color:red;\"><tr><td>1</td></tr></tbody></table>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md, err := render.HTMLToMarkdown(tc.htmlIn, base)
			if err != nil {
				t.Fatalf("HTMLToMarkdown(%q) failed: %v", tc.htmlIn, err)
			}
			rt, err := render.MarkdownToHTML(md)
			if err != nil {
				t.Fatalf("MarkdownToHTML(%q) failed: %v", md, err)
			}
			if !render.EquivHTML(rt, tc.htmlIn, base) {
				t.Fatalf("round-trip mismatch:\n--- MD ---\n%q\n--- GOT ---\n%q\n--- WANT ---\n%q", md, render.CanonHTMLWithBase(rt, base), render.CanonHTMLWithBase(tc.htmlIn, base))
			}
		})
	}
}

func TestSubpathURLsEscapedFragmentsMathWhitespaceAndLocalLoss(t *testing.T) {
	subBase := "https://example.test/lab"
	if render.EquivHTML(
		`<p><a href="/experiments.php?mode=view&amp;id=1">x</a></p>`,
		`<p><a href="https://example.test/lab/experiments.php?mode=view&amp;id=1">x</a></p>`,
		subBase,
	) {
		t.Error("root-relative /experiments.php must NOT match subpath /lab/experiments.php")
	}
	if !render.EquivHTML(
		`<p><a href="/lab/experiments.php?mode=view&amp;id=1">x</a></p>`,
		`<p><a href="https://example.test/lab/experiments.php?id=1&amp;mode=view">x</a></p>`,
		subBase,
	) {
		t.Error("root-relative /lab/experiments.php should match subpath /lab/experiments.php")
	}
	if !render.EquivHTML(
		`<p><a href="experiments.php?mode=view&amp;id=1#a%20b">x</a></p>`,
		`<p><a href="https://example.test/lab/experiments.php?id=1&amp;mode=view#a%20b">x</a></p>`,
		subBase,
	) {
		t.Error("path-relative URL with escaped fragment should match subpath baseURL")
	}
	canonFrag := render.CanonHTMLWithBase(`<p><a href="https://example.test/lab/experiments.php?mode=view&amp;id=1#foo%29bar">x</a></p>`, subBase)
	if !strings.Contains(canonFrag, "#foo%29bar") {
		t.Errorf("expected escaped fragment #foo%%29bar to stay escaped in CanonHTML, got %q", canonFrag)
	}

	if render.CanonHTML(`<table><tbody style="color:red;"><tr><td>x</td></tr></tbody></table>`) ==
		render.CanonHTML(`<table><tbody><tr><td>x</td></tr></tbody></table>`) {
		t.Error("CanonHTML must preserve <tbody style=...> instead of unwrapping it")
	}

	multiAligned := "<p>$$\n\\begin{aligned}\nx &amp;= a*b \\\\\ny &amp;&lt; c\n\\end{aligned}\n$$</p>"
	collapsedAligned := "<p>$$ \\begin{aligned} x &amp;= a*b \\\\ y &amp;&lt; c \\end{aligned} $$</p>"
	if render.EquivHTML(multiAligned, collapsedAligned, subBase) {
		t.Error("math spans must preserve exact whitespace and newlines")
	}
	verbDoubleSpace := "<p>$\\verb|a  b|$</p>"
	verbSingleSpace := "<p>$\\verb|a b|$</p>"
	if render.EquivHTML(verbDoubleSpace, verbSingleSpace, subBase) {
		t.Error("math spans must distinguish whitespace in \\verb|a  b| vs \\verb|a b|")
	}
	commentedMath := "<p>$$x % comment\n+ y$$</p>"
	collapsedCommented := "<p>$$x % comment + y$$</p>"
	if render.EquivHTML(commentedMath, collapsedCommented, subBase) {
		t.Error("math with unescaped % TeX comment must preserve exact newlines")
	}

	if !render.HasLocalLoss(
		`<p><img src="https://example.test/lab/app/download.php?f=a/1&amp;name=fig.png&amp;storage=1" alt="My caption"> text</p>`,
		`<p><img src="https://example.test/lab/app/download.php?f=a/1&amp;name=fig.png&amp;storage=1" alt=""> text</p>`,
		subBase,
	) {
		t.Error("expected HasLocalLoss=true when meaningful img alt caption was stripped")
	}
	if render.HasLocalLoss(
		`<p><img src="https://example.test/lab/app/download.php?f=a/1&amp;name=fig.png&amp;storage=1" alt="fig.png"> text</p>`,
		`<p><img src="https://example.test/lab/app/download.php?f=a/1&amp;name=fig.png&amp;storage=1" alt=""> text</p>`,
		subBase,
	) {
		t.Error("expected HasLocalLoss=false when img alt was merely the filename")
	}
}

func TestEquivHTMLPlainMathEdgeCases(t *testing.T) {
	base := "https://elab.example"
	cases := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{
			name: "escaped_dollar_collapses_outer_spaces",
			a:    `<p>cost \$5   and   \$10</p>`,
			b:    `<p>cost \$5 and \$10</p>`,
			want: true,
		},
		{
			name: "inline_paren_math_preserves_spaces",
			a:    `<p>before  \(a  +  b\)  after</p>`,
			b:    `<p>before \(a + b\) after</p>`,
			want: false,
		},
		{
			name: "inline_paren_math_collapses_outer_spaces",
			a:    `<p>before   \(a  +  b\)   after</p>`,
			b:    `<p>before \(a  +  b\) after</p>`,
			want: true,
		},
		{
			name: "display_bracket_math_crosses_blank_line",
			a:    "<p>\\[a\n\nb\\]</p>",
			b:    "<p>\\[a b\\]</p>",
			want: false,
		},
		{
			name: "display_dollar_math_crosses_blank_line",
			a:    "<p>$$a\n\nb$$</p>",
			b:    "<p>$$a b$$</p>",
			want: false,
		},
		{
			name: "inline_dollar_math_stops_at_blank_line",
			a:    "<p>$a\n\nb  c$</p>",
			b:    "<p>$a b c$</p>",
			want: true,
		},
		{
			name: "inline_paren_math_stops_at_blank_line",
			a:    "<p>\\(a\n\nb  c\\)</p>",
			b:    "<p>\\(a b c\\)</p>",
			want: true,
		},
		{
			name: "nested_braces_in_dollar_math_preserve_spaces",
			a:    `<p>${a$  b}$</p>`,
			b:    `<p>${a$ b}$</p>`,
			want: false,
		},
		{
			name: "many_unclosed_dollars_collapse_spaces",
			a:    "<p>" + strings.Repeat("${a  ", 2000) + "end</p>",
			b:    "<p>" + strings.Repeat("${a ", 2000) + "end</p>",
			want: true,
		},
		{
			name: "many_unclosed_dollars_across_blank_lines_collapse_spaces",
			a:    "<p>" + strings.Repeat("$a  \n\n", 2000) + "end</p>",
			b:    "<p>" + strings.Repeat("$a ", 2000) + "end</p>",
			want: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := render.EquivHTML(tc.a, tc.b, base); got != tc.want {
				t.Errorf("EquivHTML(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
