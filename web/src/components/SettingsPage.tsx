import { Show } from "solid-js";
import { isAdmin } from "../pocketbase";
import type { Printer } from "../types";
import { BambuCard } from "./BambuCard";
import { HomeAssistantCard } from "./HomeAssistantCard";
import { Icon } from "./Icon";
import { PrintersCard } from "./PrintersCard";
import { ProfileCard } from "./ProfileCard";
import { UsersCard } from "./UsersCard";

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
        <HomeAssistantCard />
        <UsersCard />
      </Show>
    </main>
  );
}
