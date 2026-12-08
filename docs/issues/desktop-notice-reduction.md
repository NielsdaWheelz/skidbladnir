# desktop notice paths exceed the reduction target

the desktop notice cutover adds 455 net production lines against `a586d754`. the window presenter and condition files grew from 627 code lines and 157 decision arms to 925 and 192. catalog's displaced notice-only code was 75 lines and 23 arms. the full affected layout path grew from 559 code lines and 135 arms to 597 and 132.

the cutover removes pseudo-rows and duplicate status projection. it adds operation and timer correlation, painted-action authorization, issue inspection, and retained catalog coverage. duplicate admission and rendering in the remaining producers are the best candidates for removal. counting only the removed pseudo-rows would conceal the new work performed by their replacements.

resolved when the paths frozen at red reach 20% of baseline in lines and decision arms, new helpers and changed callers included, and the terminal acceptance journeys still pass. reproduce with `git diff a586d754 --numstat -- 'internal/**/*.go' 'internal/compositor/compositor.conf'` excluding existing test files, then compare the frozen slices.
