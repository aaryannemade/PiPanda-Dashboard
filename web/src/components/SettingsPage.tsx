import { Show, useContext } from "solid-js";
import { PrintersContext } from "../lib/printers";
import { isAdmin } from "../pocketbase";
import { BambuCard } from "./BambuCard";
import { Icon } from "./Icon";
import { ManagementCard } from "./ManagementCard";
import { PrintersCard } from "./PrintersCard";
import { ProfileCard } from "./ProfileCard";

export function SettingsPage() {
  const printers = useContext(PrintersContext);
  return (
    <main class="settings">
      <header class="settings-head">
        <Icon name="settings" size={26} />
        <h1>Settings</h1>
      </header>
      <ProfileCard />
      <Show when={isAdmin()}>
        <BambuCard onPrintersChanged={printers.reload} />
        <PrintersCard printers={printers.list() ?? []} onChanged={printers.reload} />
        <ManagementCard />
      </Show>
    </main>
  );
}
