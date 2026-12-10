// phone-prose.js -- the attributes of a phone field the operator writes
// prose in (a message, a comment, a task, an agent's brief).
//
// No browser spell-check: on Android, Chrome's own spell-check draws a red
// squiggle and, when the word is tapped, opens its native suggestion menu
// (a fix / Add to dictionary / Delete) over the keyboard's suggestion strip;
// while that menu is up the keyboard's autocorrect and backspace stop
// working, and editing instead of picking from it drops the keyboard. The
// keyboard (Gboard) already corrects and suggests as the operator types.
//
// spellcheck="false" removes only Chrome's squiggle and menu: Chromium
// passes the keyboard its suggestions and autocorrect from autocomplete and
// autocorrect, never from spellcheck (ImeUtils.computeEditorInfo, content/
// public/android/.../input/ImeUtils.java: autocomplete="off" is what asks
// for no suggestions, autocorrect="off" what drops autocorrect). So these
// fields never set autocomplete="off", and they ask for autocorrect and
// sentence capitals outright rather than leaving them to the default.
//
// Not for a field that takes a command or a name (Type into's terminal
// input, a slug search): those keep autocorrect and capitals off.
export const PROSE = Object.freeze({ spellcheck: false, autocorrect: 'on', autocapitalize: 'sentences' });
