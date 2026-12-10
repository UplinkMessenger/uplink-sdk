// A space's chat from the command line: joins it, says a line where one is given, and prints what it hears.
//
//   dart run example/chat.dart <hub url> <space link | new> <name> [line]
import 'dart:io';

import 'package:uplink_sdk/uplink_sdk.dart';

Future<void> main(List<String> args) async {
  if (args.length < 3) {
    stderr.writeln('chat <hub url> <space link | new> <name> [line]');
    exit(2);
  }
  final keys = Keys.generate();
  final space = args[1] == 'new' ? Space.create('Space', keys) : Space.fromLink(args[1]);
  if (args[1] == 'new') print(space.link);
  final hub = await Hub.connect(args[0], keys, 'cli');
  final chat = await SpaceChat.open(hub, space, args[2]);
  chat.events.listen((e) {
    if (e is MessageEvent) print('${e.message.name}: ${e.message.text}');
  });
  if (args.length > 3) await chat.send(args[3]);
  await Future<void>.delayed(const Duration(seconds: 10));
  await chat.close();
  await hub.close();
}
