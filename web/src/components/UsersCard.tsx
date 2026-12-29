import { For, Show, createResource, createSignal } from "solid-js";
import { errorText } from "../api";
import { createAction } from "../lib/action";
import { user, users } from "../pocketbase";
import type { User } from "../types";
import { Feedback } from "./Feedback";

export function UsersCard() {
  const action = createAction();
  const [list, { refetch }] = createResource(() => users().getFullList({ sort: "email" }));
  const [email, setEmail] = createSignal("");
  const [password, setPassword] = createSignal("");
  const [role, setRole] = createSignal<User["role"]>("member");
  const [removing, setRemoving] = createSignal<string>();

  const add = (event: Event) => {
    event.preventDefault();
    void action.run(async () => {
      const address = email().trim();
      await users().create({ email: address, password: password(), passwordConfirm: password(), role: role() });
      setEmail("");
      setPassword("");
      setRole("member");
      void refetch();
      return `${address} can now sign in.`;
    });
  };

  const remove = (id: string) => {
    if (removing() !== id) {
      setRemoving(id);
      return;
    }
    void action.run(async () => {
      await users().delete(id);
      void refetch();
    });
  };

  return (
    <section class="settings-card" aria-label="Users">
      <h2>Users</h2>
      <p class="settings-muted settings-spaced">Everyone can see and control all printers. Only admins can change settings.</p>
      <Feedback action={action} />
      <Show when={list.error}><p class="settings-error" role="alert">{errorText(list.error)}</p></Show>
      <ul class="device-list user-list">
        <For each={list.error ? [] : list.latest}>{(item) => (
          <li class="user-row">
            <span class="device-info">
              <span class="device-name">{item.email}</span>
              <Show when={item.id !== user()?.id} fallback={<span class="device-meta">Admin · you</span>}>
                <select class="user-role" aria-label={`Role of ${item.email}`} value={item.role} disabled={action.busy()}
                  onChange={(event) => {
                    const next = event.currentTarget.value as User["role"];
                    void action.run(async () => {
                      try {
                        await users().update(item.id, { role: next });
                      } finally {
                        void refetch();
                      }
                    });
                  }}>
                  <option value="member">Member</option>
                  <option value="admin">Admin</option>
                </select>
              </Show>
            </span>
            <Show when={item.id !== user()?.id}>
              <button type="button" class="settings-button ghost danger" disabled={action.busy()} onClick={() => remove(item.id)}>
                {removing() === item.id ? "Really remove?" : "Remove"}
              </button>
            </Show>
          </li>
        )}</For>
      </ul>

      <h3>Add a user</h3>
      <form class="settings-form" onSubmit={add}>
        <label>
          <span>Email</span>
          <input type="email" autocomplete="off" required value={email()} onInput={(event) => setEmail(event.currentTarget.value)} />
        </label>
        <label>
          <span>Password (at least 8 characters)</span>
          <input type="password" autocomplete="new-password" minlength="8" required value={password()} onInput={(event) => setPassword(event.currentTarget.value)} />
        </label>
        <label>
          <span>Role</span>
          <select value={role()} onChange={(event) => setRole(event.currentTarget.value as User["role"])}>
            <option value="member">Member</option>
            <option value="admin">Admin</option>
          </select>
        </label>
        <button type="submit" class="settings-button" disabled={action.busy()}>Add user</button>
      </form>
    </section>
  );
}
