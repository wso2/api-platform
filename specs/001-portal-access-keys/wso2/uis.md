# **UIs**

# 1. Summary

| Portal | Screen / Component | Change | Notes |
| :---- | :---- | :---- | :---- |
| API Portal | Settings → Portal Access Keys | New | A list, with dialogs to create, open, remove and delete |

# 2. User Flows

**Give a control plane a key**

1. The administrator chooses **Create key**, enters a name and saves.
2. The portal shows the key once, with **Copy**.
3. The administrator chooses **I've copied the key**. The list shows the new Portal Access Key.

**Rotate a key**

1. The administrator chooses a Portal Access Key in the list. A dialog shows its keys.
2. The administrator chooses **Rotate**. The new key is shown once in the dialog, above the list of keys.
3. After moving the control plane to the new key, the administrator removes the old one in the same dialog.

# 3. Screen: Portal Access Keys

**Purpose**: give control planes access to the organization, and take it away.

**Entry points**: the Settings menu.

**Permissions**: organization administrators, as for the rest of Settings. The panel is absent when the feature is off, its tables are missing, or the operator hid it.

**Elements**

| Element | Type | Behaviour | Validation |
| :---- | :---- | :---- | :---- |
| List | Table | Name, creator, creation time, last use. A row opens the details dialog. | - |
| Create key | Button | Opens the create dialog. Off when the organization has 10. | - |
| Name | Input | Names the control plane. | Required, at most 255 characters |
| Copy | Button | Copies the key and says **Copied**. | - |
| Rotate | Button | Adds a key and shows it once. Always available; the portal holds the limit. | - |
| Remove | Button per key | Asks to confirm, then revokes the key. Off for the only key. | - |
| Delete | Button per row | Asks to confirm, then deletes the Portal Access Key and all its keys. | - |

**States**

| State | Presentation |
| :---- | :---- |
| Loading | The list comes with the page. The button of a running request shows its progress. |
| Empty | "No keys yet. Create one, then enter it in the control plane." |
| Populated | The list, newest first |
| Error | "The keys could not be loaded. Try again later." Create key is off. |
| At the limit | Create key is off, and the description says to delete a key that is no longer used |
| A key is being shown | A click outside the dialog does not close it |

**Messages**

| Trigger | Type | Text |
| :---- | :---- | :---- |
| A key is created or rotated | Warning | "Copy it now. It won't be shown again." / "Copy the new key now. It won't be shown again." |
| Rotate at the key limit | Error | "This Portal Access Key has the most keys it can hold. Remove an old key, then rotate." |
| A key is removed | Success | "Key removed." |
| A Portal Access Key is deleted | Success | "Key deleted." |

# 4. Cross-cutting UI Concerns

* **Accessibility**: the dialogs are labelled, icon buttons have accessible names, and the name in each row is a button that the keyboard can reach. The limit is written as text, not only as a tooltip.
* **Internationalization**: the text is in English in the templates, as on the rest of the Settings page.
* **Output encoding**: names are escaped by the template and written as text by the script, never as markup.
