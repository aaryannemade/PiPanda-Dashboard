import type { JSX } from "@solidjs/web";
import { Show, createEffect, createMemo, createSignal, onSettled } from "solid-js";
import { errorText, openMediaSession } from "./api";
import { BottomNav } from "./components/BottomNav";
import { SignInPage } from "./components/SignInPage";
import { PrintersContext } from "./lib/printers";
import { pb, printers, refreshSession, user } from "./pocketbase";
import type { Printer } from "./types";

/** The media cookie lasts an hour. */
const MEDIA_RENEW_MS = 30 * 60_000;

function Main(props: { children: JSX.Element }) {
  const [list, setList] = createSignal<Printer[]>();
  const [error, setError] = createSignal<string>();
  const [mediaReady, setMediaReady] = createSignal(false);
  let mediaRenewed = 0;

  const load = async () => {
    try {
      setList(await printers().getFullList({ sort: "created" }));
      setError(undefined);
    } catch (err) {
      setError(errorText(err));
    }
  };

  const renewMedia = async () => {
    if (Date.now() - mediaRenewed < MEDIA_RENEW_MS) return;
    try {
      await openMediaSession();
      mediaRenewed = Date.now();
      setMediaReady(true);
    } catch {
      // The camera stays hidden; the next tick tries again.
    }
  };

  onSettled(() => {
    void refreshSession();
    void load();
    void renewMedia();
    const timer = window.setInterval(() => void renewMedia(), 60_000);
    // Phones suspend timers and connections in the background.
    const onVisible = () => {
      if (document.visibilityState !== "visible") return;
      void renewMedia();
      void load();
    };
    document.addEventListener("visibilitychange", onVisible);
    const watching = printers().subscribe("*", () => void load());
    // Without this handler a rejected subscription is an unhandled error; the
    // list still refreshes when the page becomes visible.
    watching.catch(() => undefined);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisible);
      void watching.then((stop) => stop()).catch(() => undefined);
    };
  });

  return (
    <PrintersContext value={{ list, error, reload: () => void load(), mediaReady }}>
      <div class="app-shell">
        {props.children}
        <BottomNav />
      </div>
    </PrintersContext>
  );
}

/** The root layout. Its children are the page for the current address. */
function App(props: { children: JSX.Element }) {
  const userId = createMemo(() => user()?.id);
  // The realtime connection belongs to one session. Never reuse it for another.
  createEffect(userId, (id) => {
    if (!id) void pb.realtime.unsubscribe().catch(() => undefined);
  });
  return (
    <Show when={userId()} keyed fallback={<SignInPage />}>
      <Main>{props.children}</Main>
    </Show>
  );
}

export default App;
