import { useEffect, useState, type MouseEvent } from 'react';
import { nativeShell, type INativeShell } from '@/next/lib/native/native';
import Icon from '@/next/ui/icon';
import './desktop-workspace-switch.css';

type Workspace = { shell: INativeShell; name: string; icon: string };

/** The hub's page draws it too and has a dictionary of its own, so the texts come from the page. */
interface IDesktopWorkspaceSwitchProps {
  label: (workspace: string) => string;
  failed: string;
}

const DesktopWorkspaceSwitch = ({ label, failed }: IDesktopWorkspaceSwitchProps) => {
  const [workspace, setWorkspace] = useState<Workspace | null>(null);
  const [iconFailed, setIconFailed] = useState(false);
  const [menuFailed, setMenuFailed] = useState(false);

  useEffect(() => {
    let active = true;
    void nativeShell()
      .then(async (shell) => {
        if (!shell?.has('workspace.menu') || !shell.has('workspace.current')) return;
        const info = await shell.call('workspace.current');
        if (active) setWorkspace({ shell, ...info });
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);

  if (!workspace) return null;
  const open = (event: MouseEvent<HTMLButtonElement>) => {
    setMenuFailed(false);
    const anchor = event.currentTarget.getBoundingClientRect();
    void workspace.shell
      .call('workspace.menu', { x: anchor.left, y: anchor.bottom })
      .catch(() => setMenuFailed(true));
  };
  return (
    <>
      <button
        type="button"
        className="hx-desktop-workspaces"
        aria-haspopup="menu"
        aria-label={label(workspace.name)}
        title={workspace.name}
        onClick={open}
      >
        {iconFailed ? (
          <span aria-hidden="true">{[...workspace.name.trim()][0]}</span>
        ) : (
          <img src={workspace.icon} alt="" draggable={false} onError={() => setIconFailed(true)} />
        )}
        <span className="hx-desktop-workspaces__add" aria-hidden="true">
          <Icon name="plus" />
        </span>
      </button>
      {menuFailed && (
        <span className="hx-desktop-workspaces__error" role="alert">
          {failed}
        </span>
      )}
    </>
  );
};

export default DesktopWorkspaceSwitch;
