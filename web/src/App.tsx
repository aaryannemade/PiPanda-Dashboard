import { Match, Show, Switch, createEffect, createMemo, createSignal, on, onCleanup, onMount } from "solid-js";
import { errorText, openMediaSession } from "./api";
import { BottomNav, type View } from "./components/BottomNav";
import { ConnectionBanner } from "./components/ConnectionBanner";
import { EmptyDashboard } from "./components/EmptyDashboard";
import { PrinterDashboard } from "./components/PrinterDashboard";
import { SettingsPage } from "./components/SettingsPage";
import { SignInPage } from "./components/SignInPage";
import { pb, printers, refreshSession, user } from "./pocketbase";
import type { Printer } from "./types";

const SELECTED_KEY = "pipanda:printer";
/** The media cookie lasts an hour. */
const MEDIA_RENEW_MS = 30 * 60_000;

function Main() {
  const [view, setView] = createSignal<View>("devices");
  const [list, setList] = createSignal<Printer[]>();
  const [error, setError] = createSignal<string>();
  const [selected, setSelected] = createSignal(localStorage.getItem(SELECTED_KEY));
  const [mediaReady, setMediaReady] = createSignal(false);
  let mediaRenewed = 0;

  const enabled = createMemo(() => (list() ?? []).filter((printer) => printer.enabled));
  const currentId = createMemo(() => (enabled().find((printer) => printer.id === selected()) ?? enabled()[0])?.id);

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

  onMount(() => {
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
    onCleanup(() => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisible);
      void watching.then((stop) => stop()).catch(() => undefined);
    });
  });

  const select = (id: string) => {
    localStorage.setItem(SELECTED_KEY, id);
    setSelected(id);
  };

  return (
    <div class="app-shell">
      <Switch>
        <Match when={view() === "settings"}>
          <SettingsPage printers={list() ?? []} onPrintersChanged={() => void load()} />
        </Match>
        <Match when={currentId()} keyed>
          {(id) => <PrinterDashboard id={id} printers={enabled()} onSelect={select} mediaReady={mediaReady()} />}
        </Match>
        <Match when={true}>
          <main class="dashboard">
            <ConnectionBanner message={error()} onRetry={() => void load()} />
            <Show when={list()}>
              <EmptyDashboard disabled={(list() ?? []).length > 0} onOpenSettings={() => setView("settings")} />
            </Show>
          </main>
        </Match>
      </Switch>
      <BottomNav view={view()} onNavigate={setView} />
    </div>
  );
}

function App() {
  const userId = createMemo(() => user()?.id);
  // The realtime connection belongs to one session. Never reuse it for another.
  createEffect(on(userId, (id) => {
    if (!id) void pb.realtime.unsubscribe().catch(() => undefined);
  }));
  return (
    <Show when={userId()} keyed fallback={<SignInPage />}>
      <Main />
    </Show>
  );
}

export default App;
