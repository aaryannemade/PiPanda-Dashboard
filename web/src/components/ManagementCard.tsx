/** Users and Home Assistant are edited as records in PocketBase's dashboard. */
export function ManagementCard() {
  return (
    <section class="settings-card" aria-label="Users and Home Assistant">
      <h2>Users and Home Assistant</h2>
      <p class="settings-muted settings-spaced">
        Accounts, passwords, the Home Assistant connection and its entities are managed in PocketBase.
      </p>
      <div class="settings-actions">
        <a class="settings-button ghost" href="/_/" target="_blank" rel="noopener">Open PocketBase</a>
      </div>
    </section>
  );
}
