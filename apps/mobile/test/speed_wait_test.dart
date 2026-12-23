import 'package:flutter_test/flutter_test.dart';
import 'package:hedioum/text.dart';

void main() {
  test('the speed test pause reads as a countdown', () {
    expect(const T('en').speedAgain(151), 'You can test again in 2:31.');
    expect(const T('en').speedAgain(5), 'You can test again in 0:05.');
    expect(const T('fa').speedAgain(151), '۲:۳۱ دیگر می‌توانید دوباره تست کنید.');
  });
}
