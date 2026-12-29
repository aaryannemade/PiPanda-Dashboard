import { Show } from "solid-js";
import type { Action } from "../lib/action";

export function Feedback(props: { action: Action }) {
  return (
    <>
      <Show when={props.action.error()}>
        <p class="settings-error" role="alert">{props.action.error()}</p>
      </Show>
      <Show when={props.action.notice()}>
        <p class="settings-notice" role="status">{props.action.notice()}</p>
      </Show>
    </>
  );
}
