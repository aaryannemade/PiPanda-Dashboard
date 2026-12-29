import { Show } from "solid-js";
import { isAdmin } from "../pocketbase";
import type { Printer } from "../types";
import { BambuCard } from "./BambuCard";
import { Icon } from "./Icon";
import { ManagementCard } from "./ManagementCard";
import { PrintersCard } from "./PrintersCard";
import { ProfileCard } from "./ProfileCard";

interface SettingsPageProps {
  printers: Printer[];
  onPrintersChanged: () => void;
}

export function SettingsPage(props: SettingsPageProps) {
  return (
    <main class="settings">
      <header class="settings-head">
        <Icon name="settings" size={26} />
        <h1>Settings</h1>
      </header>
      <ProfileCard />
      <Show when={isAdmin()}>
        <BambuCard onPrintersChanged={props.onPrintersChanged} />
        <PrintersCard printers={props.printers} onChanged={props.onPrintersChanged} />
        <ManagementCard />
      </Show>
    </main>
  );
}
