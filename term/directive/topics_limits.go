package directive

// limitsPage is the numbers this server enforces, in one place.
//
// THEY WERE SCATTERED — a window here, a search cap there, a grace period in a usage
// line — and the caller who needs one is the caller who just hit it. A page is also where
// the DIFFERENCE between the two kinds of number can be stated once: a size to stay under
// is honoured above its default, a ceiling is clamped, and only one of the two is worth
// arguing with.
//
// EVERY NUMBER HERE IS PINNED BY A TEST that reads the constant where one exists
// (limits_page_test.go), because a page of numbers is the kind of text that goes stale in
// silence.
const limitsPage = `limits — the numbers this server enforces, and which ones are walls

TWO KINDS, AND THE DIFFERENCE DECIDES WHAT TO DO ABOUT IT. A SIZE TO STAY UNDER is a
default with a published number behind it: ask for more and you get it, and the reply says
what happened. A CEILING is clamped or refused, so asking for more costs a turn — narrow
the question instead.

  reply window     bytes_limit 8192 (stay under 32768; 0 = channel only; floor 4)
                   lines_limit 200 (stay under 2000; 0 = no line limit)
                   total_bytes_limit 32768 for the whole reply (a budget, not a wall:
                   raise it as high as you are willing to read)
                   on_bytes_overflow / on_lines_overflow: truncate (default) or fold.
                   truncate = the window's bytes are returned and Truncated says how
                   much was withheld; fold = NO bytes this time, with a Folded header
                   naming the span and the --cursor that fetches it — the choice for a
                   caller that wants a handle on the gap instead of half an answer
  time             timeout 2s by default; 60 is the wait to STAY UNDER, not a wall. The
                   real one belongs to the transport in front of you: a peer call gets
                   15s here, and a client's own bridge may give up sooner
  file read        8 MiB per read. A bigger range is cut and says has_more: true — page
                   with --offset/--bytes, or --mode file to move it without it passing
                   through a reply at all
  search           file 1 MiB — a bigger file is NAMED as skipped, not searched
                   matches 5000 — a CEILING with no cursor to page with: narrow with
                   --glob / --name, or read the one file. --grep-limit cannot exceed it
                   --context 0-20 per side, --grep-limit 1-5000 (default 200)
  directory        --limit 1-10000 (default 200), --depth 1-10 (listing 1, search 5)
  terminal         1-4096 rows and columns
  ports            1-65535. Omit --local-port for a free local or dynamic listener
  host             --dial-timeout-seconds 1-600 (default 30)
  notify           --for 1-86400 seconds (default 10), or --sticky until dismissed
  frames           the last 2048 frames or 8 MiB per peer, whichever fills first
  task receipts    a finished transfer stays answerable for 10 minutes
  pipeline         NO reply window over a transfer with '|': a copy is its whole span (a
                   task, 202) and call ... | write ... writes the whole answer. bytes_limit
                   caps what a REPLY hands a context, and none of these bytes enter one
  close --grace    a session waits 5s by default; the range is 0–60
  pooled conn      15s: an idle pooled SSH transport (behind 'use:<host>') closes after
                   this, and the next call dials again. Nothing reaps the 'use:<host>'
                   SESSION row — it stays in 'ls' until you close it
  names            64 bytes for a host, extension, alias or caller namespace
  nesting          an extension that calls termcp back: 8 hops

NOTHING HERE IS SILENT. A number that stopped an answer is in the reply that it stopped:
Truncated and Content-Range for a window, Still-Running and Waited for time, Dropped for a
frame ring, directories_not_walked for a walk, "N file(s) skipped" for a search. That is
the rule the numbers exist to serve — "nothing is there" and "you were not shown it" must
never arrive in the same shape, and a cap that does not say it fired is worse than no cap.
`
