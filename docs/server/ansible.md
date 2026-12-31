# Config management (Ansible)

Install the same [systemd user service](systemd.md) on several Linux hosts.
First install tclaude, tmux and the harnesses on each host and
[sign in as the service user](index.md#what-a-headless-box-changes).

Set the binary and PATH for your hosts. Keep tokens out of the template.
The CLI reads the service account's private operator token file.

`tclaude-agentd.service.j2`:

```ini
[Unit]
Description=tclaude agentd

[Service]
Type=simple
Environment=PATH={{ tclaude_path }}
ExecStart={{ tclaude_bin }} agentd serve --no-tray --dashboard-port {{ tclaude_dashboard_port }} --persist-operator-token
KillMode=process
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

`tclaude.yml`:

```yaml
- hosts: tclaude_servers
  become: true
  vars:
    tclaude_user: tclaude
    tclaude_home: "/home/{{ tclaude_user }}"
    tclaude_bin: "{{ tclaude_home }}/.local/bin/tclaude"
    tclaude_dashboard_port: 7878
    tclaude_path: "{{ tclaude_home }}/.local/bin:{{ tclaude_home }}/.local/share/mise/shims:/usr/local/bin:/usr/bin:/bin"
  tasks:
    - name: Keep the user manager running without a login
      ansible.builtin.command: loginctl enable-linger {{ tclaude_user }}
      args:
        creates: "/var/lib/systemd/linger/{{ tclaude_user }}"

    - name: Create the user unit directory
      ansible.builtin.file:
        path: "{{ tclaude_home }}/.config/systemd/user"
        state: directory
        owner: "{{ tclaude_user }}"
        mode: "0755"

    - name: Look up the user's UID
      ansible.builtin.command: id -u {{ tclaude_user }}
      register: uid
      changed_when: false

    - name: Install the agentd user unit
      ansible.builtin.template:
        src: tclaude-agentd.service.j2
        dest: "{{ tclaude_home }}/.config/systemd/user/tclaude-agentd.service"
        owner: "{{ tclaude_user }}"
        mode: "0644"
      register: unit

    - name: Enable and (re)start agentd
      become_user: "{{ tclaude_user }}"
      environment:
        XDG_RUNTIME_DIR: "/run/user/{{ uid.stdout }}"
      ansible.builtin.systemd_service:
        name: tclaude-agentd.service
        scope: user
        enabled: true
        state: "{{ 'restarted' if unit.changed else 'started' }}"
        daemon_reload: "{{ unit.changed }}"
```

Run the play against your inventory with `ansible-playbook -i inventory tclaude.yml`.
A changed template restarts only agentd. [KillMode=process](systemd.md#restarts-and-whether-the-agents-survive-them)
keeps the agent panes alive.

## Then open the dashboard

Tunnel to the configured port and open a sign-in link as the service user:

```bash
ssh -L 7878:127.0.0.1:7878 you@server
sudo -iu tclaude tclaude harness ls
sudo -iu tclaude tclaude agent dashboard --print
```

See [Dashboard](../dashboard.md).
