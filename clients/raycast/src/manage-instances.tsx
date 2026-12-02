import { Action, ActionPanel, Alert, confirmAlert, Icon, List, showToast, Toast } from "@raycast/api";
import { usePromise } from "@raycast/utils";
import { ConnectForm } from "./connect";
import { loadInstances, removeInstance } from "./instances";

export default function Command() {
  const { data, isLoading, revalidate } = usePromise(loadInstances);

  return (
    <List isLoading={isLoading} searchBarPlaceholder="Connected hubs">
      <List.EmptyView
        icon={Icon.Plug}
        title="No hubs connected"
        description="Connect a hub to see your chats."
        actions={
          <ActionPanel>
            <Action.Push title="Connect Hub" icon={Icon.Plus} target={<ConnectForm onDone={revalidate} />} />
          </ActionPanel>
        }
      />
      {(data ?? []).map((i) => (
        <List.Item
          key={i.id}
          icon={Icon.Globe}
          title={i.name}
          subtitle={i.url}
          accessories={[{ text: i.email }]}
          actions={
            <ActionPanel>
              <Action.Push title="Connect Another Hub" icon={Icon.Plus} target={<ConnectForm onDone={revalidate} />} />
              <Action.Push
                title="Reconnect Hub"
                icon={Icon.ArrowClockwise}
                target={<ConnectForm url={i.url} name={i.name} onDone={revalidate} />}
              />
              <Action.OpenInBrowser title="Open Hub" url={i.url} />
              <Action
                title="Disconnect & Revoke"
                icon={Icon.Trash}
                style={Action.Style.Destructive}
                onAction={async () => {
                  if (
                    await confirmAlert({
                      title: `Disconnect ${i.name}?`,
                      message: "Raycast will revoke this device token on the hub and remove the saved connection.",
                      primaryAction: { title: "Disconnect & Revoke", style: Alert.ActionStyle.Destructive },
                    })
                  ) {
                    let revoked = false;
                    try {
                      const res = await fetch(`${i.url.replace(/\/+$/, "")}/api/auth/device/revoke`, {
                        method: "POST",
                        headers: { Authorization: `Bearer ${i.token}` },
                      });
                      revoked = res.ok || res.status === 401;
                    } catch {
                      revoked = false;
                    }
                    await removeInstance(i.id);
                    await showToast({
                      style: revoked ? Toast.Style.Success : Toast.Style.Failure,
                      title: revoked ? "Hub disconnected and token revoked" : "Disconnected locally; server revoke failed",
                      message: revoked ? undefined : "Open hub settings to revoke the token manually.",
                    });
                    revalidate();
                  }
                }}
              />
            </ActionPanel>
          }
        />
      ))}
    </List>
  );
}
