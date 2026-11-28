// This file is derived from tmux 3.8's cmd.c (cmd_template_replace) and
// arguments.c (args_make_commands), whose copyright and permission
// notices follow.
//
// From cmd.c:
//
// Copyright (c) 2007 Nicholas Marriott <nicholas.marriott@gmail.com>
//
// Permission to use, copy, modify, and distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF MIND, USE, DATA OR PROFITS, WHETHER
// IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING
// OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
//
// From arguments.c:
//
// Copyright (c) 2010 Nicholas Marriott <nicholas.marriott@gmail.com>
//
// Permission to use, copy, modify, and distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF MIND, USE, DATA OR PROFITS, WHETHER
// IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING
// OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

package command

import "strings"

// ReplaceTemplate puts s into template as argument idx (1 to 9), as tmux's
// cmd_template_replace: every %idx becomes s, and the first %% not yet
// replaced does too, with each single quote in s written as
//
//	'\''
//
// so that s stays one word inside single quotes. %idx% and %%% put s in
// with \ before each of "\$;~, for double quotes.
func ReplaceTemplate(template, s string, idx int) string {
	if !strings.Contains(template, "%") {
		return template
	}
	var b strings.Builder
	replaced := false
	for i := 0; i < len(template); {
		ch := template[i]
		i++
		if ch != '%' {
			b.WriteByte(ch)
			continue
		}
		var quote byte // 0, '\'' or '"'
		switch {
		case i < len(template) && template[i] >= '1' && template[i] <= '9' && int(template[i]-'0') == idx:
			i++
			if i < len(template) && template[i] == '%' {
				quote = '"'
				i++
			}
		case i < len(template) && template[i] == '%' && !replaced:
			replaced = true
			i++
			quote = '\''
			if i < len(template) && template[i] == '%' {
				quote = '"'
				i++
			}
		default:
			b.WriteByte(ch)
			continue
		}
		writeArg(&b, s, quote)
	}
	return b.String()
}

// writeArg writes s for a quote of 0, '\” or '"', as ReplaceTemplate.
func writeArg(b *strings.Builder, s string, quote byte) {
	for j := 0; j < len(s); j++ {
		c := s[j]
		switch {
		case (quote == '\'' || quote == 'p') && c == '\'':
			b.WriteString(`'\''`)
			continue
		case quote == '\'' && c == '\\':
			// Outside the quotes: in them, a backslash before a newline
			// in the template would join the lines.
			b.WriteString(`'\\'`)
			continue
		case quote == '"' && strings.IndexByte("\"\\$;~", c) >= 0:
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
}

// ExpandTemplate puts args into template as arguments 1, 2 and so on, as
// tmux's args_make_commands does before parsing the result: %N is
// argument N and the k-th %% is argument k; a %N or %% with no argument
// stays as it is, as does any in a # comment or escaped (\%, which the
// parser reads as a plain %; tmux would replace it). Inside quotes each is
// quoted for those quotes, quotes being where the parser (Split) finds
// them. Outside
// them, as in tmux, %% is quoted for single quotes, %%% and %N% for
// double quotes, and %N goes in as it is, which is what lets the
// template %1 make the answer the command line.
//
// tmux replaces one argument at a time (ReplaceTemplate for each in
// turn), so text typed into one answer is read again as template: an
// answer of %2 pulls in the second answer, and %N inside quotes isn't
// quoted, so a ' in an answer ends the quote. This makes one pass over
// the template instead, so what was typed is only ever inserted, quoted
// for where it goes. For answers without % or quoting characters the
// result is the same as tmux's.
func ExpandTemplate(template string, args []string) string {
	if !strings.Contains(template, "%") {
		return template
	}
	// Where each byte is (quotes, comments) as the parser reads it, so a
	// quote mark in a comment, say, can't mislead the quoting.
	states := scanStates(template)
	var b strings.Builder
	next := 0 // the argument the next %% takes
	for i := 0; i < len(template); {
		ch := template[i]
		i++
		if ch != '%' || i == len(template) || states[i-1] == scanComment || states[i-1] == scanEscaped {
			b.WriteByte(ch)
			continue
		}
		start := i - 1
		var arg int // 1-based
		percents := template[i] == '%'
		switch d := template[i]; {
		case d >= '1' && d <= '9':
			arg = int(d - '0')
		case d == '%':
			next++
			arg = next
		default:
			b.WriteByte(ch)
			continue
		}
		i++
		dq := i < len(template) && template[i] == '%'
		if dq {
			i++
		}
		var quote byte // inside quotes, quoted for them
		switch {
		case states[start] == scanSingle:
			quote = '\''
		case states[start] == scanDouble:
			quote = '"'
		case dq:
			quote = '"'
		case percents:
			quote = 'p' // as for single quotes, but bare: a backslash goes in as it is
		}
		if arg > len(args) {
			b.WriteString(template[start:i])
			continue
		}
		writeArg(&b, args[arg-1], quote)
	}
	return b.String()
}
