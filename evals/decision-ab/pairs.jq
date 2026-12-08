# Offline renderer: emit only the two messages for each independent request.
. as $s | .cases | to_entries[] | .key as $i | .value as $c |
(if $i % 2 == 0 then ["A","B"] else ["B","A"] end)[] as $arm |
{case:$c.id, arm:$arm, messages:[
  {role:"system",content:($s.common + "\n" + $s.arms[$arm])},
  {role:"user",content:($c.event + "\n" + ($c.options | to_entries | map("\(.key+1). \(.value)") | join("\n")))}
]}
