#Requires -Modules @{ ModuleName = 'Pester'; RequiredVersion = '5.9.1' }
# A240 (R96e, R63): a change that would delete stored pages, because it puts
# an alias on a template with "Don't store pages" on, is asked about as
# ConfirmImpact High, with the count; -Force and -Confirm:$false go ahead
# without asking; -WhatIf says the count and changes nothing; a change that
# deletes nothing is as before. The API is replaced (Invoke-PaApi mocked);
# the API's own half is internal/acceptance/a240_test.go. Made-up data only.

BeforeAll {
    $manifest = Join-Path -Path $PSScriptRoot -ChildPath '../PagerArchive/PagerArchive.psd1'
    Import-Module -Name $manifest -Force

    # What -WhatIf wrote to the host, read back from a transcript.
    function Get-WhatIfText([scriptblock] $Script) {
        $path = Join-Path -Path $TestDrive -ChildPath "whatif-$([guid]::NewGuid()).txt"
        $null = Start-Transcript -Path $path
        try { $null = & $Script } finally { $null = Stop-Transcript }
        @(Get-Content -Path $path | Where-Object -FilterScript { $_ -like 'What if:*' })
    }

    # A fake API for a child process, as the module's Invoke-PaApi: one
    # template, "Test service" (Id 7), whose pages aren't stored; an alias
    # 0200006 (Id 6) on no template; adding or moving an alias onto the
    # template covers 12 stored pages, and is refused until confirmed.
    $script:fakeApi = @'
& (Get-Module PagerArchive) {
    function script:Invoke-PaApi {
        param($Method, $Path, $Query, $Body, $RawBody, [int[]] $Accept = @(), $TimeoutSec)
        if ($Path -eq '/api/v1/admin/templates') {
            return @([pscustomobject]@{ id = 7; name = 'Test service'; agency = 'Test Service'; colour = $null; agency_profile = $null; icon = $null; aliases = 0 })
        }
        if ($Method -eq 'GET' -and $Path -eq '/api/v1/admin/aliases/6') {
            return [pscustomobject]@{ id = 6; pattern = '0200006'; name = 'Test pager six'; template_id = $null; ignored = $false }
        }
        if ($Method -eq 'GET') {
            return [pscustomobject]@{ more = $false; aliases = @([pscustomobject]@{ id = 6; pattern = '0200006'; name = 'Test pager six'; template_id = $null; template = $null; colour = $null; ignored = $false }) }
        }
        if ($Body.ContainsKey('dry_run')) { return [pscustomobject]@{ pages_to_delete = 12 } }
        if ($Body['template_id'] -and -not $Body.ContainsKey('confirm_delete')) {
            return [pscustomobject]@{ error = 'This deletes 12 stored pages. Confirm to go ahead.'; code = 'confirm_delete_pages'; pages = 12 }
        }
        "CHANGED $Method $Path" | Out-File -FilePath $env:PA_A240_LOG -Append
        if ($Method -eq 'POST') { return [pscustomobject]@{ id = 9 } }
    }
}
'@

    # Runs a command in a child process with no console, and says whether
    # it asked (a prompt fails there) and whether it changed anything.
    function Invoke-Child([string] $Command) {
        $log = Join-Path -Path $TestDrive -ChildPath "changes-$([guid]::NewGuid()).txt"
        $script = @"
Import-Module '$manifest'
$script:fakeApi
try { `$null = $Command -ErrorAction Stop; 'no prompt' } catch { if (`$_.Exception.Message -like '*prompt*' -or `$_.FullyQualifiedErrorId -like '*HostException*') { 'prompted' } else { "error: `$(`$_.Exception.Message)" } }
"@
        $env:PA_A240_LOG = $log
        try {
            $answer = & (Get-Process -Id $PID).Path -NoProfile -NonInteractive -Command $script
        } finally {
            Remove-Item -Path Env:PA_A240_LOG
        }
        @{ Answer = @($answer)[-1]; Changed = @(if (Test-Path -Path $log) { Get-Content -Path $log }) }
    }
}

Describe 'A240: a change that deletes stored pages asks as ConfirmImpact High (R96e)' {
    It 'New-PagerArchiveAlias asks, and changes nothing until answered' {
        $r = Invoke-Child -Command "New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service'"
        $r.Answer | Should -Be 'prompted'
        $r.Changed | Should -BeNullOrEmpty
    }
    It 'New-PagerArchiveAlias -Force goes ahead without asking' {
        $r = Invoke-Child -Command "New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -Force"
        $r.Answer | Should -Be 'no prompt'
        $r.Changed | Should -Be 'CHANGED POST /api/v1/admin/aliases'
    }
    It 'New-PagerArchiveAlias -Confirm:$false goes ahead without asking' {
        $r = Invoke-Child -Command "New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -Confirm:`$false"
        $r.Answer | Should -Be 'no prompt'
        $r.Changed | Should -Be 'CHANGED POST /api/v1/admin/aliases'
    }
    It 'New-PagerArchiveAlias -Force -Confirm still asks' {
        (Invoke-Child -Command "New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -Force -Confirm").Answer | Should -Be 'prompted'
    }
    It 'New-PagerArchiveAlias with $ConfirmPreference None goes ahead without asking' {
        # The session's own preference (global, as a module sees it).
        $r = Invoke-Child -Command "`$ConfirmPreference = 'None'; New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service'"
        $r.Answer | Should -Be 'no prompt'
        $r.Changed | Should -Be 'CHANGED POST /api/v1/admin/aliases'
    }
    It 'Set-PagerArchiveAlias asks before moving an alias onto the template, and -Force doesn''t' {
        $r = Invoke-Child -Command "Set-PagerArchiveAlias -Pattern 0200006 -Template 'Test service'"
        $r.Answer | Should -Be 'prompted'
        $r.Changed | Should -BeNullOrEmpty
        $r = Invoke-Child -Command "Set-PagerArchiveAlias -Pattern 0200006 -Template 'Test service' -Force"
        $r.Answer | Should -Be 'no prompt'
        $r.Changed | Should -Be 'CHANGED PUT /api/v1/admin/aliases/6'
    }
    It 'a change that deletes no stored pages doesn''t ask (no template)' {
        $r = Invoke-Child -Command "New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five'"
        $r.Answer | Should -Be 'no prompt'
        $r.Changed | Should -Be 'CHANGED POST /api/v1/admin/aliases'
    }
}

Describe 'A240: the count, the confirmation and -WhatIf (R96e)' {
    BeforeEach {
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -eq '/api/v1/admin/templates' -and $Method -eq 'GET' } -MockWith {
            @([pscustomobject]@{ id = 7; name = 'Test service'; agency = 'Test Service'; colour = $null; agency_profile = $null; icon = $null; aliases = 0 }
                [pscustomobject]@{ id = 8; name = 'Test other'; agency = 'Test Other'; colour = $null; agency_profile = $null; icon = $null; aliases = 0 })
        }
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -eq '/api/v1/admin/aliases' -and $Method -eq 'GET' } -MockWith {
            [pscustomobject]@{ more = $false; aliases = @(
                    [pscustomobject]@{ id = 6; pattern = '0200006'; name = 'Test pager six'; template_id = $null; template = $null; colour = $null; ignored = $false }
                    [pscustomobject]@{ id = 9; pattern = '0200005'; name = 'Test pager five'; template_id = 7; template = 'Test service'; colour = $null; ignored = $false }) }
        }
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -eq '/api/v1/admin/aliases/6' -and $Method -eq 'GET' } -MockWith {
            [pscustomobject]@{ id = 6; pattern = '0200006'; name = 'Test pager six'; template_id = $null; ignored = $false }
        }
        # Template 7's pages aren't stored: 12 stored pages, asked about
        # until confirmed. Template 8, or none, deletes nothing.
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -like '/api/v1/admin/aliases*' -and $Method -in 'POST', 'PUT' } -MockWith {
            if ($Body.dry_run) { return [pscustomobject]@{ pages_to_delete = $(if ($Body.template_id -eq 7) { 12 } else { 0 }) } }
            if ($Body.template_id -eq 7 -and -not $Body.confirm_delete) {
                return [pscustomobject]@{ error = 'This deletes 12 stored pages. Confirm to go ahead.'; code = 'confirm_delete_pages'; pages = 12 }
            }
            if ($Method -eq 'POST') { [pscustomobject]@{ id = 9 } }
        }
    }

    It 'asks with the count and the alias, and sends the change again confirmed' {
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { $true }
        $out = New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -ErrorAction Stop
        $out.Id | Should -Be 9
        Should -Invoke -ModuleName PagerArchive Confirm-PaPageDeletion -ParameterFilter { $Pages -eq 12 -and $Target -eq '0200005 (Test pager five)' } -Times 1 -Exactly
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'POST' -and -not $Body.confirm_delete } -Times 1 -Exactly
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'POST' -and $Body.confirm_delete -and $Body.template_id -eq 7 } -Times 1 -Exactly
    }
    It 'the question says the count, and that deleted pages can''t be brought back' {
        $message = & (Get-Module PagerArchive) { Get-PaDeleteMessage -Pages 12 -Target '0200005 (Test pager five)' }
        $message | Should -Be "This deletes 12 stored pages (0200005 (Test pager five)), as their template's pages aren't stored. Deleted pages can't be brought back; backups keep them until they age out."
        & (Get-Module PagerArchive) { Get-PaDeleteMessage -Pages 1 -Target 'x' } | Should -BeLike 'This deletes 1 stored page (x)*'
    }
    It 'answered No, changes nothing, outputs nothing and writes no error' {
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { $false }
        $all = @(New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' 2>&1)
        $all.Count | Should -Be 0
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'POST' -and $Body.confirm_delete } -Times 0 -Exactly
    }
    It 'New-PagerArchiveAlias -WhatIf says the count, from the API''s dry run, and changes nothing' {
        $text = @(Get-WhatIfText -Script { New-PagerArchiveAlias -Pattern 0200005 -Name 'Test pager five' -Template 'Test service' -WhatIf })
        $text.Count | Should -Be 2
        $text[0] | Should -BeLike '*"Add alias" on target "0200005 (Test pager five)"*'
        $text[1] | Should -BeLike 'What if: This deletes 12 stored pages (0200005 (Test pager five))*'
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'POST' -and $Body.dry_run } -Times 1 -Exactly
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'POST' -and -not $Body.dry_run } -Times 0 -Exactly
    }
    It 'Set-PagerArchiveAlias -WhatIf says the count for a move onto the template, and changes nothing' {
        $text = @(Get-WhatIfText -Script { Set-PagerArchiveAlias -Pattern 0200006 -Template 'Test service' -WhatIf })
        $text.Count | Should -Be 2
        $text[1] | Should -BeLike 'What if: This deletes 12 stored pages (0200006 (Test pager six, Id 6))*'
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'PUT' -and $Body.dry_run -and $Body.template_id -eq 7 } -Times 1 -Exactly
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -eq 'PUT' -and -not $Body.dry_run } -Times 0 -Exactly
    }
    It '-WhatIf on a change that deletes nothing says only what it says already' {
        $text = @(Get-WhatIfText -Script { New-PagerArchiveAlias -Pattern 0200007 -Name 'Test pager seven' -Template 'Test other' -WhatIf })
        $text.Count | Should -Be 1
        $text[0] | Should -BeLike '*"Add alias" on target "0200007 (Test pager seven)"*'
    }
    It 'a change that deletes nothing is sent once, as before, and never asks' {
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { throw 'asked' }
        $out = New-PagerArchiveAlias -Pattern 0200007 -Name 'Test pager seven' -Template 'Test other' -ErrorAction Stop
        $out | Should -Not -BeNullOrEmpty
        Set-PagerArchiveAlias -Pattern 0200006 -Template 'Test other' -ErrorAction Stop
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -in 'POST', 'PUT' } -Times 2 -Exactly
        Should -Invoke -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Method -in 'POST', 'PUT' -and ($Body.confirm_delete -or $Body.dry_run) } -Times 0 -Exactly
    }
    It 'another refusal is still an error with the API''s code' {
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -eq '/api/v1/admin/aliases' -and $Method -eq 'POST' } -MockWith {
            [pscustomobject]@{ error = '0200005 already has the alias "Test pager five".'; code = 'duplicate_alias' }
        }
        $errors = @(New-PagerArchiveAlias -Pattern 0200005 -Name 'Another pager' 2>&1)
        $errors.Count | Should -Be 1
        $errors[0].FullyQualifiedErrorId | Should -Be 'duplicate_alias,New-PagerArchiveAlias'
        $errors[0].CategoryInfo.Category | Should -Be 'ResourceExists'
    }
}

Describe 'A240: Import-PagerArchiveAlias asks with the dry run''s count (R96e)' {
    BeforeEach {
        $script:importCalls = [System.Collections.Generic.List[object]]::new()
        Mock -ModuleName PagerArchive Invoke-PaApi -ParameterFilter { $Path -eq '/api/v1/admin/aliases/import' } -MockWith {
            $script:importCalls.Add(@{ dry_run = $Body.dry_run; confirm_delete = [bool]$Body['confirm_delete'] })
            [pscustomobject]@{ rows = @([pscustomobject]@{ index = 1; pattern = '0200005'; name = 'Test pager five'; result = 'added' })
                conflicts = @(); templates_created = @(); plan = 'p'; pages_to_delete = $script:pages
            }
        }
        $script:row = [pscustomobject]@{ address = '0200005'; alias = 'Test pager five'; agency = 'Test service' }
    }
    It 'asks with the count, and imports confirmed' {
        $script:pages = 12
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { $true }
        $out = $script:row | Import-PagerArchiveAlias -Confirm:$false
        $out.Applied | Should -BeTrue
        Should -Invoke -ModuleName PagerArchive Confirm-PaPageDeletion -ParameterFilter { $Pages -eq 12 } -Times 1 -Exactly
        $script:importCalls.Count | Should -Be 2
        $script:importCalls[1].confirm_delete | Should -BeTrue
    }
    It 'answered No, imports nothing' {
        $script:pages = 12
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { $false }
        $out = $script:row | Import-PagerArchiveAlias
        $out.Applied | Should -BeFalse
        $script:importCalls.Count | Should -Be 1
    }
    It 'asks in a console-less child process, and -Force doesn''t' {
        $make = "[pscustomobject]@{ address = '0200005'; alias = 'Test pager five' }"
        $fake = "& (Get-Module PagerArchive) { function script:Invoke-PaApi { [pscustomobject]@{ rows = @([pscustomobject]@{ index = 1; pattern = '0200005'; name = 'x'; result = 'added' }); conflicts = @(); templates_created = @(); plan = 'p'; pages_to_delete = 12 } } }"
        foreach ($case in @(@{ Args = ''; Want = 'prompted' }, @{ Args = '-Force'; Want = 'no prompt' }, @{ Args = '-Confirm:$false'; Want = 'no prompt' })) {
            $script = @"
Import-Module '$manifest'
$fake
try { `$null = $make | Import-PagerArchiveAlias $($case.Args) -ErrorAction Stop; 'no prompt' } catch { 'prompted' }
"@
            & (Get-Process -Id $PID).Path -NoProfile -NonInteractive -Command $script | Should -Be $case.Want -Because "Import-PagerArchiveAlias $($case.Args)"
        }
    }
    It '-WhatIf says the count and imports nothing' {
        $script:pages = 12
        $text = @(Get-WhatIfText -Script { $script:row | Import-PagerArchiveAlias -WhatIf })
        $text.Count | Should -Be 2
        $text[1] | Should -BeLike 'What if: This deletes 12 stored pages (*'
        $script:importCalls.Count | Should -Be 1
    }
    It 'an import that deletes nothing doesn''t ask, and sends no confirmation' {
        $script:pages = 0
        Mock -ModuleName PagerArchive Confirm-PaPageDeletion -MockWith { throw 'asked' }
        $out = $script:row | Import-PagerArchiveAlias
        $out.Applied | Should -BeTrue
        $script:importCalls.Count | Should -Be 2
        $script:importCalls[1].confirm_delete | Should -BeFalse
    }
}
