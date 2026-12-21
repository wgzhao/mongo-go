# VHS tape for mongo-go README SQL demo.
# Run from the repository root after seeding demo_shop:
#   ./bin/mongo-go mongodb://localhost:27017/demo_shop --quiet -f site/assets/demo-seed.js
#   vhs site/assets/demo.tape

Output site/assets/demo.gif

Set Shell "zsh"
Set FontFamily "JetBrains Mono"
Set FontSize 20
Set LineHeight 1.15
Set Width 1120
Set Height 760
Set Padding 22
Set Framerate 30
Set TypingSpeed 30ms
Set Theme "Catppuccin Mocha"
Set WindowBar Colorful
Set BorderRadius 8

Hide
Type 'export PATH="$PWD/bin:$PATH" && clear'
Enter
Sleep 400ms
Show

Sleep 300ms
Type "mongo-go mongodb://localhost:27017/demo_shop --quiet --no-history"
Enter
Sleep 700ms

# 1. Multi-clause SQL query: INNER JOIN + WHERE + GROUP BY + HAVING + ORDER BY + LIMIT
Type "SELECT u.name, u.tier, COUNT(*) AS orders, SUM(o.amount) AS total"
Enter
Type "FROM users u INNER JOIN orders o ON u._id = o.userId"
Enter
Type "WHERE o.status = 'paid'"
Enter
Type "GROUP BY u.name, u.tier HAVING SUM(o.amount) >= 200"
Enter
Type "ORDER BY total DESC LIMIT 5;"
Enter
Sleep 2s

# 2. Show compiled MongoDB native query with EXPLAIN
Type "EXPLAIN SELECT name, tier, city FROM users WHERE tier = 'gold' ORDER BY spent DESC LIMIT 5;"
Enter
Sleep 1.8s

# 3. Switch to vertical output and inspect live execution stats with EXPLAIN ANALYZE
Type "\format vertical"
Enter
Sleep 400ms
Type "EXPLAIN ANALYZE SELECT name, tier, city FROM users WHERE tier = 'gold' ORDER BY spent DESC LIMIT 5;"
Enter
Sleep 2.5s

Type "exit"
Enter
Sleep 500ms
