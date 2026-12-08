# Deploying Helios on k3s

The full k3s walkthrough now lives in the documentation site:
[docs/K3S.md](../../docs/K3S.md).

The manifests in this directory are the source used by that guide.

SSH inventory mode is covered in the guide's
[SSH inventory section](../../docs/K3S.md#6-ssh-inventory-mode-optional) and in
[docs/INVENTORY.md](../../docs/INVENTORY.md). The managed host runs only `sshd`
and `python3`; an agent on a controller runs Ansible over SSH.
