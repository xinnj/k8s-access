/**
 * How close to the end still counts as "at the bottom". A live output box and the
 * transcript both keep following new lines while the reader is this close, so a rounding
 * error or one line's height never detaches a reader who is watching the end.
 */
export const FOLLOW_SLACK = 24;

/** Whether a scroll box is showing (or nearly showing) its last line. */
export function isAtBottom(scrollTop: number, scrollHeight: number, clientHeight: number): boolean {
  return scrollHeight - clientHeight - scrollTop <= FOLLOW_SLACK;
}
