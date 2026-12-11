// Against a real relay: `UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub dart test`. Skipped without it.
// A relay of your own for it: `dart run bin/relay.dart --port 8787` in github.com/UplinkMessenger/uplink-relay.
// The Rust test needs `cargo build --example chat` at the repository's root too.
import 'dart:convert';
import 'dart:io';

import 'package:test/test.dart';
import 'package:uplink_sdk/uplink_sdk.dart';

void main() {
  final url = Platform.environment['UPLINK_TEST_HUB'];
  final skip = url == null ? 'set UPLINK_TEST_HUB to a relay of your own' : false;
  bool? said(ChatEvent e, String text) => e is MessageEvent && e.message.text == text ? true : null;
  Future<void> sleep(int ms) => Future<void>.delayed(Duration(milliseconds: ms));

  test('two installs talk in a space; a latecomer catches up; a ban holds', () async {
    final owner = Keys.generate();
    final space = Space.create('Global chat', owner);

    final a = await Hub.connect(url!, owner, 'sdk-test');
    final chatA = await SpaceChat.open(a, space, 'Platform');
    final b = await Hub.connect(url, Keys.generate(), 'sdk-test');
    final chatB = await SpaceChat.open(b, Space.fromLink(space.link), 'Guest');

    final heardA = chatB.next((e) => said(e, 'hello from the platform'));
    await chatA.send('hello from the platform');
    expect(await heardA, isTrue);
    final heardB = chatA.next((e) => said(e, 'hello back'));
    await chatB.send('hello back');
    expect(await heardB, isTrue);

    // b takes a name: a is told, and b's messages carry it.
    final told =
        chatA.next((e) => e is HelloEvent && e.person.id == b.id && e.person.name == 'Guest Two' ? true : null);
    chatB.rename(' Guest Two ');
    expect(chatB.name, 'Guest Two');
    expect(await told, isTrue);
    final named = chatA.next((e) => e is MessageEvent && e.message.text == 'named now' ? e.message.name : null);
    await chatB.send('named now');
    expect(await named, 'Guest Two');

    // Someone who comes later is handed what the hub kept.
    final c = await Hub.connect(url, Keys.generate(), 'sdk-test');
    final chatC = await SpaceChat.open(c, space, 'Late');
    await sleep(1500);
    final texts = chatC.messages.map((m) => m.text);
    expect(texts, containsAll(['hello from the platform', 'hello back']));

    // The owner bans b: everyone stops hearing b.
    chatA.ban(b.id);
    await sleep(800);
    expect(chatC.roster.banned, contains(b.id));
    final heardBanned = chatC
        .next((e) => said(e, 'am I still here?'), timeout: const Duration(seconds: 2))
        .then((_) => true, onError: (_) => false);
    try {
      await chatB.send('am I still here?');
    } catch (_) {}
    expect(await heardBanned, isFalse, reason: 'nobody hears a banned install');

    for (final h in [a, b, c]) {
      await h.close();
    }
  }, skip: skip);

  final rust = File('../target/debug/examples/chat');
  test('Dart and Rust hear each other, and Rust catches up on what was said before', () async {
    final owner = Keys.generate();
    final space = Space.create('Interop', owner);
    final hub = await Hub.connect(url!, owner, 'dart');
    final chat = await SpaceChat.open(hub, space, 'Dart');
    await chat.send('said in Dart before Rust came');

    final fromRust = chat.next(
      (e) => e is MessageEvent && e.message.name == 'Rust' ? e.message.text : null,
      timeout: const Duration(seconds: 20),
    );
    final child = await Process.start(rust.path, [url, space.link, 'Rust', 'said in Rust', '--for', '4']);
    final out = child.stdout.transform(utf8.decoder).join();
    expect(await fromRust, 'said in Rust');
    await chat.send('said in Dart while Rust listens');
    await child.exitCode;
    final heard = (await out).trim().split('\n').where((l) => l.isNotEmpty).map((l) => (jsonDecode(l) as Map)['text']);
    expect(heard, containsAll(['said in Dart before Rust came', 'said in Dart while Rust listens']));
    await hub.close();
  }, skip: url == null ? skip : (rust.existsSync() ? false : 'cargo build --example chat first'));

  test('a roster held from before is believed where the owner signed it; a close says its code', () async {
    final owner = Keys.generate();
    final space = Space.create('Held roster', owner);
    final guest = Keys.generate();
    // Signed by the owner and kept from before, but no longer among the room's newest packets (here: never said).
    final next = Roster.first(space.owner, space.kind).next();
    next.banned.add(guest.id);
    final held = next.signedBy(owner);
    final hubs = <Hub>[];
    Future<Hub> hub(Keys keys, [String device = 'sdk-test']) async {
      final h = await Hub.connect(url!, keys, device);
      hubs.add(h);
      return h;
    }

    try {
      final chatB = await SpaceChat.open(await hub(Keys.generate()), space, 'Guest', roster: held);
      expect(chatB.roster.version, held.version);
      expect(chatB.roster.banned, contains(guest.id));
      // One the owner didn't sign is not believed.
      final forged = held.clone()..sig = null;
      final chatC = await SpaceChat.open(await hub(Keys.generate()), space, 'Guest', roster: forged);
      expect(chatC.roster.version, 0);

      // The same name and device again takes the first one's place: it is told 4409. Closing one's own says no code.
      final d1 = await hub(guest, 'same device');
      final replaced = d1.events.firstWhere((e) => e is HubClosed).timeout(const Duration(seconds: 10));
      final d2 = await hub(guest, 'same device');
      expect((await replaced as HubClosed).code, 4409);
      final mine = d2.events.firstWhere((e) => e is HubClosed).timeout(const Duration(seconds: 10));
      await d2.close();
      expect((await mine as HubClosed).code, isNull);
    } finally {
      for (final h in hubs) {
        await h.close();
      }
    }
  }, skip: skip);

  test('a history is held to the roster as live messages are', () async {
    final owner = Keys.generate();
    final space = Space.create('Held to the roster', owner);
    final a = await Hub.connect(url!, owner, 'sdk-test');
    final chatA = await SpaceChat.open(a, space, 'Owner');
    final bannedId = Keys.generate().id;
    chatA.ban(bannedId);

    // Someone answering a newcomer's catching up names a banned writer beside an ordinary one.
    final f = await Hub.connect(url, Keys.generate(), 'sdk-test');
    await SpaceChat.open(f, space, 'Forger');
    final b = await Hub.connect(url, Keys.generate(), 'sdk-test');
    final chatB = await SpaceChat.open(b, space, 'Newcomer');
    await sleep(1000);
    expect(chatB.roster.banned, contains(bannedId));
    final member = chatB.next((e) => said(e, 'from a member'));
    f.sendRoomTo(space.chatRoom, b.id, seal(space.key, jsonEncode({'t': 'hist', 'to': b.id, 'm': [
      {'id': 'aaaaaaaaaaaaaaaa', 'x': 'from the banned', 'at': 1, 'n': 'Banned', 'f': bannedId},
      {'id': 'bbbbbbbbbbbbbbbb', 'x': 'from a member', 'at': 2, 'n': 'Member', 'f': '0123456789abcdef0123456789abcdef'},
    ]})));
    expect(await member, isTrue);
    expect(chatB.messages.map((m) => m.text), isNot(contains('from the banned')),
        reason: 'a banned writer\'s words taken from a history');
    for (final h in [a, f, b]) {
      await h.close();
    }
  }, skip: skip);

  test('the automod: blocked unsent, held until the owner lets it through, the approval handed to a latecomer, rules '
      'signed', () async {
    const rude = 'you are a stupid bitch';
    final owner = Keys.generate();
    final space = Space.create('Automod', owner);
    final a = await Hub.connect(url!, owner, 'sdk-test');
    final chatA = await SpaceChat.open(a, space, 'Owner');
    final memberKeys = Keys.generate();
    final b = await Hub.connect(url, memberKeys, 'sdk-test');
    final chatB = await SpaceChat.open(b, space, 'Member');
    final c = await Hub.connect(url, Keys.generate(), 'sdk-test');
    final chatC = await SpaceChat.open(c, space, 'Other member');
    final hubs = [a, b, c];
    try {
      await sleep(500);

      // What it blocks never goes out.
      await expectLater(
        chatB.send('n1gg3r'),
        throwsA(isA<AutomodBlocked>().having((e) => '$e', 'text', 'blocked by the automod: slur')),
      );

      // What it holds goes out held: its writer sees it, the owner is told, another member isn't shown it.
      final held = chatA.next((e) => e is HeldEvent && e.message.text == rude ? e : null);
      final sent = await chatB.send(rude);
      expect(sent.automod?.action, AutomodAction.hold);
      expect(chatB.messages.map((m) => m.text), contains(rude), reason: 'its writer sees it, marked held');
      final h = await held;
      expect(h.verdict.reasons.first.category, 'harassment');
      expect(chatA.mayReview, isTrue);
      expect(chatC.mayReview, isFalse);
      await sleep(300);
      expect(chatC.messages.map((m) => m.text), isNot(contains(rude)), reason: 'a member is not shown what is held');
      expect(chatC.held, hasLength(1));
      expect(() => chatC.approve(h.message.id), throwsA(isA<NotAllowed>()), reason: "a member can't let it through");

      // The owner lets it through: everyone is shown it.
      final shown = chatC.next((e) => said(e, rude));
      chatA.approve(h.message.id);
      expect(await shown, isTrue, reason: 'c was shown it once let through');
      expect(chatA.held, isEmpty);
      expect(chatC.held, isEmpty);

      // Someone who comes later is handed the approval with the history, signed by the owner.
      final d = await Hub.connect(url, Keys.generate(), 'sdk-test');
      hubs.add(d);
      final chatD = await SpaceChat.open(d, space, 'Late');
      await sleep(1500);
      expect(chatD.messages.map((m) => m.text), contains(rude), reason: 'the latecomer was shown it');
      expect(chatD.held, isEmpty);

      // An edit is looked at again: held and edited into what is fine, it is shown; shown and edited into what the
      // automod holds, it is taken out of sight; held and taken away by its writer, it is gone.
      const rude2 = 'you pathetic bitch';
      final heldAgain = chatC.next((e) => e is HeldEvent && e.message.text == rude2 ? e.message.id : null);
      final second = await chatB.send(rude2);
      expect(await heldAgain, second.id);
      final released = chatC.next((e) => e is ReleasedEvent && e.id == second.id ? e.by : null);
      chatB.edit(second.id, 'you are kind');
      expect(await released, b.id);
      expect(chatC.messages.map((m) => m.text), contains('you are kind'));
      final reheld = chatC.next((e) => e is HeldEvent && e.message.id == second.id ? e.message.text : null);
      chatB.edit(second.id, rude2);
      expect(await reheld, rude2);
      expect(chatC.messages.map((m) => m.id), isNot(contains(second.id)));
      final gone = chatC.next((e) => e is DeletedEvent && e.id == second.id ? true : null);
      chatB.delete(second.id);
      expect(await gone, isTrue);
      expect(chatC.held, isEmpty);

      // Only the owner and admins set the rules: a member can't, and rules a member signs anyway aren't taken.
      expect(
        () => chatB.setAutomod(chatB.automod.copyWith(level: AutomodLevel.off)),
        throwsA(isA<NotAllowed>().having((e) => '$e', 'text', contains('only the owner and admins'))),
      );
      final forged = SpaceAutomod.sign(space.chatRoom, const AutomodRules(level: AutomodLevel.off), 99, memberKeys);
      b.sendRoom(space.chatRoom, seal(space.key, jsonEncode({'t': 'automod', 'a': forged.toJson()})));
      await sleep(500);
      expect(chatC.automod.level, AutomodLevel.standard, reason: "a member's rules are not taken");

      // The owner turns it off: what it would have held is shown.
      final off = chatC.next((e) => e is AutomodEvent && e.rules.level == AutomodLevel.off ? true : null);
      chatA.setAutomod(chatA.automod.copyWith(level: AutomodLevel.off));
      expect(await off, isTrue, reason: "c took the owner's rules");
      final plain = chatC.next((e) => said(e, 'kys'));
      await chatB.send('kys');
      expect(await plain, isTrue, reason: 'nothing held with the automod off');

      // A bad name is shown as a stand-in, once it is back on.
      chatA.setAutomod(chatA.automod.copyWith(level: AutomodLevel.standard));
      await sleep(300);
      expect(chatC.automod.level, AutomodLevel.standard);
      final named = chatC.next((e) => e is HelloEvent && e.person.id == b.id ? e.person.name : null);
      chatB.rename('xX_n1gger_Xx');
      expect(await named, 'Member ${b.id.substring(0, 4)}');
      expect(chatB.name, 'xX_n1gger_Xx', reason: 'its owner still sees their own');
    } finally {
      for (final h in hubs) {
        await h.close();
      }
    }
  }, skip: skip, timeout: const Timeout(Duration(seconds: 60)));
}
