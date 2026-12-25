// LG Monitor Dimmer: GNOME Shell top-bar menu for the lgdim CLI.
//
// The CLI does all monitor work (DDC/CI, baseline, locking); this file only
// runs it.

import Atk from 'gi://Atk';
import Clutter from 'gi://Clutter';
import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
import GObject from 'gi://GObject';
import Pango from 'gi://Pango';
import St from 'gi://St';

import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';
import * as PanelMenu from 'resource:///org/gnome/shell/ui/panelMenu.js';
import * as PopupMenu from 'resource:///org/gnome/shell/ui/popupMenu.js';
import {Slider} from 'resource:///org/gnome/shell/ui/slider.js';

// Same scale as cmd/lgdim/level.go (levelToHW): 100..50 = backlight 100..0,
// 50..0 = below the OSD minimum, RGB gain 100%..4%. Keep both in sync.
const FLOOR = 50;
const MIN_GAIN = 4;
const SOFT_PERCENT = 50;
const APPLY_DEBOUNCE_MS = 250;
const SCROLL_STEP = 5;
// lgdim's exit status when no LG monitor is connected (cmd/lgdim/main.go).
const EXIT_NO_MONITOR = 3;
// After a display change, wait before reading: the monitor's USB control device
// can show up later than its picture, so a failed read is also retried.
const RECONNECT_DELAY_MS = 2000;
const RECONNECT_RETRIES = 3;

const ICON_BACKLIGHT = 'display-brightness-symbolic';
const ICON_DIGITAL = 'weather-clear-night-symbolic';
const ICON_CHECKED = 'object-select-symbolic';
const ICON_WARNING = 'dialog-warning-symbolic';
const MODE_ICONS = {
    'Reading': 'x-office-document-symbolic',
    'Normal': 'display-brightness-symbolic',
    'Evening': 'weather-few-clouds-night-symbolic',
    'Night': 'weather-clear-night-symbolic',
    'Dark room': 'night-light-symbolic',
};
// Two equal columns like Quick Settings tiles: room for user-defined mode names.
const CHIPS_PER_ROW = 2;

function regionOf(level) {
    return level >= FLOOR ? 'backlight' : 'digital';
}

function levelText(level) {
    level = Math.round(level);
    if (level > FLOOR)
        return `Backlight ${Math.round((level - FLOOR) * 2)}%`;
    if (level === FLOOR)
        return 'OSD minimum';
    const gain = MIN_GAIN + (level / FLOOR) * (100 - MIN_GAIN);
    return `Below minimum · gain ${Math.round(gain)}%`;
}

function findLgdim() {
    const inPath = GLib.find_program_in_path('lgdim');
    if (inPath)
        return inPath;
    const local = GLib.build_filenamev([GLib.get_home_dir(), '.local', 'bin', 'lgdim']);
    return GLib.file_test(local, GLib.FileTest.IS_EXECUTABLE) ? local : null;
}

// Backlight on while the gain is lowered: lgdim never sets this itself, but
// raising the brightness in the monitor's own menu does.
function isOffScale(state) {
    return state?.backlight > 0 && state?.gain_percent < 100;
}

// Runs lgdim and resolves with stdout; rejects with lgdim's own message and,
// if it ran, its exitStatus.
function runLgdim(bin, args, cancellable) {
    return new Promise((resolve, reject) => {
        let proc;
        try {
            proc = Gio.Subprocess.new([bin, ...args],
                Gio.SubprocessFlags.STDOUT_PIPE | Gio.SubprocessFlags.STDERR_PIPE);
        } catch (e) {
            reject(e);
            return;
        }
        proc.communicate_utf8_async(null, cancellable, (p, res) => {
            try {
                const [, stdout, stderr] = p.communicate_utf8_finish(res);
                if (p.get_successful()) {
                    resolve(stdout);
                    return;
                }
                const error = new Error((stderr || stdout || 'lgdim failed').trim().replace(/^lgdim: /, ''));
                if (p.get_if_exited())
                    error.exitStatus = p.get_exit_status();
                reject(error);
            } catch (e) {
                reject(e);
            }
        });
    });
}

// A switch row with a title and a note that stays open when toggled.
const SwitchRow = GObject.registerClass({
    Signals: {'toggled': {param_types: [GObject.TYPE_BOOLEAN]}},
}, class SwitchRow extends PopupMenu.PopupBaseMenuItem {
    _init(title, note) {
        super._init({style_class: 'lgdim-switch-row'});
        this._syncing = false;
        const text = new St.BoxLayout({
            orientation: Clutter.Orientation.VERTICAL,
            x_expand: true,
            y_align: Clutter.ActorAlign.CENTER,
        });
        this._title = new St.Label({text: title, style_class: 'lgdim-row-title'});
        this._note = new St.Label({text: note, style_class: 'lgdim-caption'});
        this._note.clutter_text.ellipsize = Pango.EllipsizeMode.NONE;
        this._note.clutter_text.line_wrap = true;
        text.add_child(this._title);
        text.add_child(this._note);
        this.add_child(text);

        this._switch = new PopupMenu.Switch(false);
        this.bind_property('reactive', this._switch, 'reactive', GObject.BindingFlags.SYNC_CREATE);
        // notify::state also fires when the handle is dragged, not only on activate().
        this._switch.connect('notify::state', () => {
            this._syncAccessible();
            if (!this._syncing)
                this.emit('toggled', this._switch.state);
        });
        this.add_child(new St.Bin({child: this._switch, y_align: Clutter.ActorAlign.CENTER}));
        this.label_actor = this._title;
        this.accessible_role = Atk.Role.CHECK_MENU_ITEM;
        this._syncAccessible();
    }

    get state() {
        return this._switch.state;
    }

    // Set from lgdim state without emitting 'toggled'.
    setState(on) {
        this._syncing = true;
        this._switch.state = on;
        this._syncing = false;
    }

    setNote(text) {
        this._note.text = text;
    }

    _syncAccessible() {
        if (this._switch.state)
            this.add_accessible_state(Atk.StateType.CHECKED);
        else
            this.remove_accessible_state(Atk.StateType.CHECKED);
    }

    activate(_event) {
        // Toggle in place; super.activate() would close the menu.
        this._switch.toggle();
    }
});

const DimIndicator = GObject.registerClass(
class DimIndicator extends PanelMenu.Button {
    _init() {
        super._init(0.5, 'LG Monitor Dimmer');
        this._bin = findLgdim();
        this._cancellable = new Gio.Cancellable();
        this._state = null;        // last good `lgdim state --json`
        this._stateError = null;   // reading the state failed
        this._actionError = null;  // the last command failed
        this._busy = 0;            // lgdim commands queued or running
        this._queue = Promise.resolve();
        this._pendingLevel = null;
        this._levelQueued = false;
        this._debounceId = 0;
        this._reconnectId = 0;     // timer for the next read after a display change
        this._retries = 0;         // failed reads still to be retried quietly
        this._dragging = false;
        this._syncingSlider = false;
        this._chips = [];
        this._modes = [];

        this._panelIcon = new St.Icon({icon_name: ICON_BACKLIGHT, style_class: 'system-status-icon'});
        this.add_child(this._panelIcon);
        this.menu.box.add_style_class_name('lgdim-menu');

        this._buildHeader();
        this._buildSlider();
        this._buildModes();
        this.menu.addMenuItem(new PopupMenu.PopupSeparatorMenuItem());
        this._buildSoft();
        this._buildReset();

        this.menu.connect('open-state-changed', (_m, open) => {
            if (open) {
                this._retries = 0; // someone is looking: show an error right away
                this._refresh();
            } else if (this._actionError) {
                this._actionError = null; // seen; do not show it again next time
                this._render();
            }
        });

        if (!this._bin) {
            this._stateError = 'lgdim was not found in PATH or ~/.local/bin. Run "make install".';
            this._render();
            return;
        }
        this._render();
        // Hidden until the first read says whether there is a monitor to control.
        this.visible = false;
        this._monitorsChangedId = Main.layoutManager.connect('monitors-changed', () => {
            this._retries = RECONNECT_RETRIES;
            this._refreshLater();
        });
        this._loadModes().then(() => this._refresh());
    }

    // ---- layout -------------------------------------------------------------

    _buildHeader() {
        const item = new PopupMenu.PopupBaseMenuItem({reactive: false, can_focus: false, style_class: 'lgdim-header'});
        const text = new St.BoxLayout({
            orientation: Clutter.Orientation.VERTICAL,
            x_expand: true,
            y_align: Clutter.ActorAlign.CENTER,
        });
        this._title = new St.Label({text: 'LG DualUp', style_class: 'lgdim-title'});
        this._status = new St.Label({text: '', style_class: 'lgdim-status'});
        this._status.clutter_text.ellipsize = Pango.EllipsizeMode.NONE; // never truncate
        this._status.clutter_text.line_wrap = true;
        text.add_child(this._title);
        text.add_child(this._status);
        item.add_child(text);

        this._numeral = new St.Label({style_class: 'lgdim-level', y_align: Clutter.ActorAlign.CENTER});
        this._warnIcon = new St.Icon({
            icon_name: ICON_WARNING,
            style_class: 'lgdim-warn-icon',
            y_align: Clutter.ActorAlign.CENTER,
            visible: false,
        });
        item.add_child(this._numeral);
        item.add_child(this._warnIcon);
        this.menu.addMenuItem(item);
    }

    _buildSlider() {
        const item = new PopupMenu.PopupBaseMenuItem({reactive: false, can_focus: false, style_class: 'lgdim-slider-row'});
        item.add_child(new St.Icon({icon_name: ICON_DIGITAL, style_class: 'lgdim-end-icon', y_align: Clutter.ActorAlign.START}));

        const column = new St.BoxLayout({orientation: Clutter.Orientation.VERTICAL, x_expand: true});
        this._slider = new Slider(1);
        this._slider.maximum_value = 2;   // value = level / 50
        this._slider.overdrive_start = 1; // notch at the OSD minimum
        this._slider.addMark(1);          // detent: snaps to the floor
        this._slider.accessible_name = 'Monitor light level';
        this._slider.add_style_class_name('lgdim-slider');

        this._sliderBin = new St.Bin({
            style_class: 'lgdim-slider-bin',
            child: this._slider,
            reactive: true,
            x_expand: true,
        });
        this._slider.connect('key-focus-in', () => this._sliderBin.add_style_pseudo_class('focus'));
        this._slider.connect('key-focus-out', () => this._sliderBin.remove_style_pseudo_class('focus'));
        column.add_child(this._sliderBin);
        column.add_child(new St.Label({
            text: 'OSD minimum',
            style_class: 'lgdim-notch-label',
            x_align: Clutter.ActorAlign.CENTER,
        }));
        item.add_child(column);

        item.add_child(new St.Icon({icon_name: ICON_BACKLIGHT, style_class: 'lgdim-end-icon', y_align: Clutter.ActorAlign.START}));
        this.menu.addMenuItem(item);

        this._slider.connect('notify::value', () => {
            if (!this._syncingSlider)
                this._userLevel(Math.round(this._slider.value * FLOOR));
        });
        this._slider.connect('drag-begin', () => (this._dragging = true));
        this._slider.connect('drag-end', () => {
            this._dragging = false;
            this._flushDebounce();
        });
    }

    _buildModes() {
        const item = new PopupMenu.PopupBaseMenuItem({reactive: false, can_focus: false, style_class: 'lgdim-modes'});
        this._modesBox = new St.BoxLayout({orientation: Clutter.Orientation.VERTICAL, x_expand: true, style_class: 'lgdim-modes-box'});
        this._modesBox.add_child(new St.Label({text: 'Modes', style_class: 'lgdim-section-label'}));
        this._chipGrid = new St.BoxLayout({orientation: Clutter.Orientation.VERTICAL, style_class: 'lgdim-chip-grid'});
        this._modesBox.add_child(this._chipGrid);
        item.add_child(this._modesBox);
        this.menu.addMenuItem(item);
    }

    _buildSoft() {
        this._soft = new SwitchRow('Extra software dim', 'Night Light changes undo it');
        this._soft.connect('toggled', (_item, on) => {
            this._actionError = null;
            this._enqueue(['soft', String(on ? SOFT_PERCENT : 100)]);
        });
        this.menu.addMenuItem(this._soft);
    }

    _buildReset() {
        this._reset = new PopupMenu.PopupImageMenuItem('Reset to saved baseline', 'edit-undo-symbolic');
        this._reset.add_style_class_name('lgdim-reset');
        this._reset.connect('activate', () => {
            this._actionError = null;
            this._enqueue(['reset']);
        });
        this.menu.addMenuItem(this._reset);
    }

    _renderChips() {
        this._chipGrid.destroy_all_children();
        this._chips = [];
        let row = null;
        this._modes.forEach((mode, i) => {
            if (i % CHIPS_PER_ROW === 0) {
                row = new St.BoxLayout({style_class: 'lgdim-chip-row', x_expand: true});
                row.layout_manager.homogeneous = true;
                this._chipGrid.add_child(row);
            }
            const icon = new St.Icon({style_class: 'lgdim-chip-icon'});
            const box = new St.BoxLayout({style_class: 'lgdim-chip-box', x_align: Clutter.ActorAlign.CENTER});
            box.add_child(icon);
            box.add_child(new St.Label({text: mode.name, y_align: Clutter.ActorAlign.CENTER}));
            const chip = new St.Button({
                style_class: `lgdim-chip lgdim-${regionOf(mode.level)}`,
                child: box,
                can_focus: true,
                x_expand: true,
                accessible_role: Atk.Role.TOGGLE_BUTTON,
                accessible_name: `${mode.name}: ${levelText(mode.level)}`,
            });
            chip.connect('clicked', () => this._userLevel(mode.level, {immediate: true}));
            row.add_child(chip);
            this._chips.push({chip, icon, mode});
        });
        // Equal chip widths in every row, left-aligned like Quick Settings tiles.
        const rest = (CHIPS_PER_ROW - this._modes.length % CHIPS_PER_ROW) % CHIPS_PER_ROW;
        for (let i = 0; i < rest; i++)
            row.add_child(new St.Widget({style_class: 'lgdim-chip-spacer', x_expand: true}));
    }

    // ---- rendering ----------------------------------------------------------

    _statusText(level) {
        if (this._pendingLevel === null && isOffScale(this._state))
            return `Backlight ${this._state.backlight}% · gain ${Math.round(this._state.gain_percent)}%`;
        return levelText(level);
    }

    // Level shown while the user is changing it, before lgdim confirms.
    _shownLevel() {
        if (this._pendingLevel !== null)
            return this._pendingLevel;
        return this._state?.level ?? null;
    }

    _render() {
        const level = this._shownLevel();
        const known = level !== null && !this._stateError;
        if (!known)
            this._panelIcon.icon_name = ICON_WARNING;

        this._numeral.visible = known;
        this._warnIcon.visible = !known;
        if (known) {
            const region = regionOf(level);
            this._numeral.text = String(Math.round(level));
            this._numeral.style_class = `lgdim-level lgdim-${region}`;
            this._panelIcon.icon_name = this._actionError ? ICON_WARNING
                : region === 'backlight' ? ICON_BACKLIGHT : ICON_DIGITAL;
            if (!this._dragging) {
                this._syncingSlider = true;
                this._slider.value = level / FLOOR;
                this._syncingSlider = false;
            }
        }

        const error = this._stateError ?? this._actionError;
        if (error) {
            this._status.style_class = 'lgdim-status lgdim-error';
            this._status.text = error;
        } else if (known) {
            this._status.style_class = 'lgdim-status';
            // The status reserves two lines in CSS, so this never re-wraps the header.
            const busy = this._busy > 0 || this._debounceId;
            this._status.text = busy ? `${this._statusText(level)}\nApplying…` : this._statusText(level);
        } else {
            this._status.style_class = 'lgdim-status';
            this._status.text = 'Reading monitor…';
        }

        const onScale = this._pendingLevel !== null || !isOffScale(this._state);
        const active = known && onScale ? this._modes.find(m => Math.abs(m.level - level) < 1)?.name : null;
        for (const {chip, icon, mode} of this._chips) {
            const on = mode.name === active;
            chip.checked = on;
            if (on)
                chip.add_accessible_state(Atk.StateType.CHECKED);
            else
                chip.remove_accessible_state(Atk.StateType.CHECKED);
            icon.icon_name = on ? ICON_CHECKED : (MODE_ICONS[mode.name] ??
                (mode.level >= FLOOR ? ICON_BACKLIGHT : ICON_DIGITAL));
        }

        if (this._state && !this._busy) {
            this._soft.setState(this._state.soft.active);
            this._soft.setNote(!this._state.soft.active && this._state.soft.percent < 100
                ? 'GNOME undid it. Switch on again'
                : 'Night Light changes undo it');
        }

        const sensitive = known;
        this._slider.reactive = sensitive;
        this._sliderBin.reactive = sensitive;
        this._sliderBin.can_focus = false;
        this._slider.can_focus = sensitive;
        for (const {chip} of this._chips)
            chip.reactive = chip.can_focus = sensitive;
        this._soft.setSensitive(sensitive);
        this._reset.setSensitive(!!this._bin);
    }

    // ---- lgdim calls ----------------------------------------------------------

    async _loadModes() {
        try {
            this._modes = JSON.parse(await runLgdim(this._bin, ['modes', '--json'], this._cancellable));
        } catch (e) {
            this._modes = [];
            this._actionError = e.message;
        }
        if (this._cancellable.is_cancelled())
            return; // disabled while lgdim was running
        this._renderChips();
        this._render();
    }

    _refreshLater() {
        if (this._reconnectId)
            GLib.Source.remove(this._reconnectId);
        this._reconnectId = GLib.timeout_add(GLib.PRIORITY_DEFAULT, RECONNECT_DELAY_MS, () => {
            this._reconnectId = 0;
            this._refresh();
            return GLib.SOURCE_REMOVE;
        });
    }

    async _refresh() {
        if (!this._bin || this._busy || this._debounceId || this._dragging)
            return;
        try {
            const s = JSON.parse(await runLgdim(this._bin, ['state', '--json'], this._cancellable));
            if (this._cancellable.is_cancelled())
                return;
            if (this._busy || this._debounceId || this._dragging)
                return; // the user moved on while we were reading
            if (typeof s?.level !== 'number' || typeof s?.soft?.active !== 'boolean')
                throw new Error('lgdim state returned unexpected output. Update lgdim.');
            this._state = s;
            this._stateError = null;
            this._retries = 0;
        } catch (e) {
            if (this._cancellable.is_cancelled())
                return;
            if (e.exitStatus === EXIT_NO_MONITOR) {
                this._hideWithoutMonitor();
                return;
            }
            if (this._retries > 0) {
                this._retries--;
                this._refreshLater();
                return;
            }
            this._stateError = `Cannot read the monitor. ${e.message}`;
        }
        this.visible = true;
        this._render();
    }

    // Nothing to control. 'monitors-changed' brings the icon back.
    _hideWithoutMonitor() {
        this.menu.close();
        this.visible = false;
        this._state = null;
        this._stateError = null;
        this._actionError = null;
        this._pendingLevel = null;
        this._render();
    }

    // All lgdim writes run one at a time, in order.
    _enqueue(args) {
        this._busy++;
        this._render();
        const job = async () => {
            const a = typeof args === 'function' ? args() : args;
            try {
                await runLgdim(this._bin, a, this._cancellable);
            } catch (e) {
                if (!this._cancellable.is_cancelled())
                    this._actionError = `Not applied: ${e.message}`;
            }
        };
        this._queue = this._queue.then(job).then(() => {
            if (this._cancellable.is_cancelled())
                return;
            this._busy--;
            if (this._busy === 0)
                this._refresh();
            else
                this._render();
        });
    }

    // The newest requested level wins; at most one level write waits in the queue.
    _requestLevel() {
        if (this._levelQueued)
            return;
        this._levelQueued = true;
        this._enqueue(() => {
            this._levelQueued = false;
            const l = this._pendingLevel;
            return ['level', String(l)];
        });
        this._queue = this._queue.then(() => {
            if (!this._levelQueued && !this._debounceId)
                this._pendingLevel = null;
        });
    }

    _userLevel(level, {immediate = false} = {}) {
        if (!this._bin)
            return;
        this._actionError = null;
        this._pendingLevel = Math.max(0, Math.min(100, level));
        this._render();
        if (this._debounceId)
            GLib.Source.remove(this._debounceId);
        this._debounceId = 0;
        if (immediate) {
            this._requestLevel();
            return;
        }
        this._debounceId = GLib.timeout_add(GLib.PRIORITY_DEFAULT, APPLY_DEBOUNCE_MS, () => {
            this._debounceId = 0;
            this._requestLevel();
            return GLib.SOURCE_REMOVE;
        });
    }

    _flushDebounce() {
        if (!this._debounceId)
            return;
        GLib.Source.remove(this._debounceId);
        this._debounceId = 0;
        this._requestLevel();
    }

    // Scroll on the panel icon: one step per notch, without opening the menu.
    vfunc_scroll_event(event) {
        const level = this._shownLevel();
        if (level === null || this._stateError)
            return Clutter.EVENT_PROPAGATE;
        let step = 0;
        switch (event.get_scroll_direction()) {
        case Clutter.ScrollDirection.UP:
            step = SCROLL_STEP;
            break;
        case Clutter.ScrollDirection.DOWN:
            step = -SCROLL_STEP;
            break;
        default:
            return Clutter.EVENT_PROPAGATE;
        }
        this._userLevel(Math.round(level / SCROLL_STEP) * SCROLL_STEP + step);
        return Clutter.EVENT_STOP;
    }

    destroy() {
        this._cancellable.cancel();
        if (this._debounceId) {
            GLib.Source.remove(this._debounceId);
            this._debounceId = 0;
        }
        if (this._reconnectId) {
            GLib.Source.remove(this._reconnectId);
            this._reconnectId = 0;
        }
        if (this._monitorsChangedId) {
            Main.layoutManager.disconnect(this._monitorsChangedId);
            this._monitorsChangedId = 0;
        }
        super.destroy();
    }
});

export default class LgdimExtension extends Extension {
    enable() {
        this._indicator = new DimIndicator();
        Main.panel.addToStatusArea(this.uuid, this._indicator);
    }

    disable() {
        this._indicator?.destroy();
        this._indicator = null;
    }
}
