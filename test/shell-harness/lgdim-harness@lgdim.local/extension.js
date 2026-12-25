// Test-only harness: runs inside a sandboxed headless gnome-shell, opens the
// LG Monitor Dimmer menu in scripted states and writes PNG screenshots.
// Never install this into a real session.

import Clutter from 'gi://Clutter';
import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
import Shell from 'gi://Shell';

import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';

const OUT = GLib.getenv('LGDIM_HARNESS_OUT');
const STATE = GLib.getenv('LGDIM_FAKE_STATE');
const ONLY = GLib.getenv('LGDIM_HARNESS_ONLY'); // optional comma list of scenario names

const sleep = ms => new Promise(resolve => {
    GLib.timeout_add(GLib.PRIORITY_DEFAULT, ms, () => {
        resolve();
        return GLib.SOURCE_REMOVE;
    });
});

function writeState(s) {
    GLib.file_set_contents(STATE, JSON.stringify(s));
}

function state(level, mode = '', soft = false, extra = {}) {
    return {
        serial: 'TEST', connector: 'DP-1', level, backlight: 0, gain_percent: 100,
        description: '', mode, soft: {percent: soft ? 50 : 100, active: soft}, ...extra,
    };
}

async function shotArea(x, y, w, h, name) {
    const file = Gio.File.new_for_path(`${OUT}/${name}.png`);
    const stream = file.replace(null, false, Gio.FileCreateFlags.NONE, null);
    await new Shell.Screenshot().screenshot_area(x, y, w, h, stream);
    stream.close(null);
}

// fromTop extends the crop up to y=0, so menu shots include the whole top bar.
async function shot(actor, name, pad = 16, fromTop = false) {
    const [x, y] = actor.get_transformed_position();
    const [w, h] = actor.get_transformed_size();
    const file = Gio.File.new_for_path(`${OUT}/${name}.png`);
    const stream = file.replace(null, false, Gio.FileCreateFlags.NONE, null);
    const shooter = new Shell.Screenshot();
    const sx = Math.max(0, Math.floor(x - pad));
    const sy = fromTop ? 0 : Math.max(0, Math.floor(y - pad));
    // Clamp to the stage: anything past its edge comes out blank.
    const ex = Math.min(global.stage.width, Math.ceil(x + w + pad));
    const ey = Math.min(global.stage.height, Math.ceil(y + h + pad));
    await shooter.screenshot_area(sx, sy, ex - sx, ey - sy, stream);
    stream.close(null);
    log(`harness: wrote ${name}.png (${Math.round(w)}x${Math.round(h)})`);
}

export default class Harness extends Extension {
    enable() {
        // The sandbox starts with default settings, so Shell would open its first-run
        // welcome dialog, whose lightbox dims the top bar and wallpaper in every shot.
        new Gio.Settings({schema_id: 'org.gnome.shell'})
            .set_string('welcome-dialog-last-shown-version', '999');
        if (Main.layoutManager._startingUp)
            Main.layoutManager.connect('startup-complete', () => this._run());
        else
            this._run();
    }

    disable() {}

    async _run() {
        try {
            await sleep(1500);
            Main.overview.hide();
            await sleep(800);
            const ind = Main.panel.statusArea['lgdim@lgdim.local'];
            if (!ind)
                throw new Error('lgdim indicator not in the panel');
            const iface = new Gio.Settings({schema_id: 'org.gnome.desktop.interface'});

            const scenarios = [
                ['dark-80-backlight', () => writeState(state(80))],
                ['dark-50-normal', () => writeState(state(50, 'Normal'))],
                ['dark-20-night-soft', () => writeState(state(20, 'Night', true))],
                ['dark-8-darkroom', () => writeState(state(8, 'Dark room'))],
                ['dark-error', () => writeState({error: 'open /dev/hidraw3: permission denied'})],
                // Brightness raised in the monitor's own menu while dimmed.
                ['dark-off-scale', () => writeState(state(34, '', false, {backlight: 40, gain_percent: 70}))],
                ['dark-busy-35', () => writeState(state(50, 'Normal', false, {delay: 2})),
                    m => m._userLevel(35, {immediate: true})],
                ['dark-action-error', () => writeState(state(50, 'Normal', false,
                    {fail_level: 'VCP 0x1A did not take value 10 after 4 attempts'})),
                    m => m._userLevel(20, {immediate: true}), 1200],
                ['dark-focus-chip', () => writeState(state(20, 'Night')), m => m._chips[1].chip.grab_key_focus()],
                ['dark-focus-checked-chip', () => writeState(state(20, 'Night')), m => m._chips[3].chip.grab_key_focus()],
                ['dark-focus-slider', () => writeState(state(65, 'Reading')), m => m._slider.grab_key_focus()],
                ['light-20-night', () => {
                    iface.set_string('color-scheme', 'prefer-light');
                    writeState(state(20, 'Night', true));
                }],
                ['light-65-reading', () => {
                    iface.set_string('color-scheme', 'prefer-light');
                    writeState(state(65, 'Reading'));
                }],
                ['dark-scale125-35', () => {
                    iface.set_string('color-scheme', 'prefer-dark');
                    iface.set_double('text-scaling-factor', 1.25);
                    writeState(state(35, 'Evening'));
                }],
            ];

            for (const scenario of scenarios) {
                const [name, setup, after] = scenario;
                while (ind._busy > 0) // a slow fake write from the last scenario
                    await sleep(100);
                if (ONLY && !ONLY.split(',').includes(name))
                    continue;
                setup();
                await sleep(900); // theme reload after style changes
                ind.menu.open(false);
                await sleep(900); // menu refresh runs the fake lgdim
                ind.menu.actor.grab_key_focus(); // no stray row highlight on the first open
                await sleep(300); // let the highlight fade out
                if (after) {
                    after(ind);
                    await sleep(scenario[3] ?? 400);
                }
                await shot(ind.menu.actor, name, 16, true);
                if (name === 'dark-20-night-soft')
                    await shot(Main.panel, 'panel-20', 0);
                ind.menu.close(false);
                await sleep(300);
            }
            iface.set_double('text-scaling-factor', 1.0);

            // Scroll on the panel icon: two notches up from 50 must write one level 60.
            if (!ONLY || ONLY.split(',').includes('scroll')) {
                writeState(state(50, 'Normal'));
                ind.menu.open(false);
                await sleep(900);
                ind.menu.close(false);
                const up = {get_scroll_direction: () => Clutter.ScrollDirection.UP};
                ind.vfunc_scroll_event(up);
                await sleep(80);
                ind.vfunc_scroll_event(up);
                await sleep(1200);
                await shot(Main.panel, 'panel-after-scroll', 0);
            }

            // Unplug, replug with a control device that is late, and check the icon.
            if (!ONLY || ONLY.split(',').includes('reconnect')) {
                const expect = (visible, what) => {
                    if (ind.visible !== visible)
                        throw new Error(`reconnect: icon visible=${ind.visible} ${what}`);
                    log(`harness: reconnect ok, icon visible=${visible} ${what}`);
                };
                writeState(state(20, 'Night'));
                ind.menu.open(false);
                await sleep(900);
                expect(true, 'with a monitor');
                writeState({no_monitor: true});
                Main.layoutManager.emit('monitors-changed');
                await sleep(3000);
                expect(false, 'after unplugging');
                if (ind.menu.isOpen)
                    throw new Error('reconnect: menu still open without a monitor');
                await shot(Main.panel, 'panel-no-monitor', 0);
                writeState({error: 'open /dev/hidraw3: no such file or directory'});
                Main.layoutManager.emit('monitors-changed');
                await sleep(3000);
                expect(false, 'while the first read still fails');
                writeState(state(20, 'Night'));
                await sleep(2500);
                expect(true, 'after the retry');
                await shot(Main.panel, 'panel-reconnected', 0);
                writeState({error: 'open /dev/hidraw3: permission denied'});
                Main.layoutManager.emit('monitors-changed');
                await sleep(10000);
                expect(true, 'with a lasting error');
                await shot(Main.panel, 'panel-lasting-error', 0);
            }

            // Reference capture: Shell's own Quick Settings, for side-by-side comparison.
            if (!ONLY || ONLY.split(',').includes('ref-quick-settings')) {
                const qs = Main.panel.statusArea.quickSettings;
                qs.menu.open(false);
                await sleep(1500);
                await shotArea(global.stage.width - 440, 0, 440, 640, 'ref-quick-settings');
                qs.menu.close(false);
            }
            GLib.file_set_contents(`${OUT}/done`, 'ok');
        } catch (e) {
            GLib.file_set_contents(`${OUT}/error.txt`, `${e}\n${e.stack}`);
            logError(e, 'harness');
        }
    }
}
