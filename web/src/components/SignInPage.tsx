import { ClientResponseError } from "pocketbase";
import { Loading, Show, createMemo, createSignal } from "solid-js";
import { errorText, fetchHealth } from "../api";
import { signIn } from "../pocketbase";
import { Icon } from "./Icon";

export function SignInPage() {
  const health = createMemo(() => fetchHealth().catch(() => undefined));
  const [email, setEmail] = createSignal("");
  const [password, setPassword] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string>();

  const submit = async (event: Event) => {
    event.preventDefault();
    if (busy()) return;
    setBusy(true);
    setError(undefined);
    try {
      await signIn(email().trim(), password());
    } catch (err) {
      setError(err instanceof ClientResponseError && err.status === 400 ? "The email or password is wrong." : errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <main class="settings sign-in">
      <header class="settings-head">
        <Icon name="printer" size={26} />
        <h1>PiPanda</h1>
      </header>
      <section class="settings-card" aria-label="Sign in">
        <h2>Sign in</h2>
        <Loading>
          <Show when={health()?.setup_required}>
            <p class="settings-notice" role="status">
              There is no account yet. Create the first one on the Pi with <code>sudo pipanda setup</code>.
            </p>
          </Show>
        </Loading>
        <Show when={error()}>
          <p class="settings-error" role="alert">{error()}</p>
        </Show>
        <form class="settings-form" onSubmit={submit}>
          <label>
            <span>Email</span>
            <input type="email" autocomplete="username" required value={email()}
              onInput={(event) => setEmail(event.currentTarget.value)} />
          </label>
          <label>
            <span>Password</span>
            <input type="password" autocomplete="current-password" required value={password()}
              onInput={(event) => setPassword(event.currentTarget.value)} />
          </label>
          <button type="submit" class="settings-button" disabled={busy()}>{busy() ? "Signing in…" : "Sign in"}</button>
        </form>
      </section>
    </main>
  );
}
