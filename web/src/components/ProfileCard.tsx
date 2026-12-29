import { signOut, user } from "../pocketbase";

export function ProfileCard() {
  return (
    <section class="settings-card" aria-label="Your account">
      <h2>Your account</h2>
      <div class="settings-account">
        <div>
          <p class="settings-account-label">Signed in as</p>
          <p class="settings-account-value">{user()?.email}</p>
        </div>
        <span class="settings-pill idle">{user()?.role === "admin" ? "Admin" : "Member"}</span>
      </div>
      <div class="settings-actions">
        <button type="button" class="settings-button ghost" onClick={() => void signOut()}>Sign out</button>
      </div>
    </section>
  );
}
