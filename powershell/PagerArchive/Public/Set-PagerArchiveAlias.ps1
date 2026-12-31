function Set-PagerArchiveAlias {
    <#
    .SYNOPSIS
    Changes aliases' templates or ignored flags.

    .DESCRIPTION
    Changes the template or the ignored flag of aliases chosen by capcode
    or pattern, or by name. Only the settings given change, and giving
    none is an error (nothing_to_change). To rename an alias, use
    Rename-PagerArchiveAlias, which takes a script block for several at
    once. Changes take effect at once, are recorded in each alias's
    history as yours (R57), and a new template re-parses the alias's pages
    (R23a).

    An alias piped from Get-PagerArchiveAlias, or any object with an Id, is
    chosen by its Id: exactly that alias, even when other aliases have the
    same name from before names were unique (R27b). Names typed or piped
    as text are matched as -Name says.
    -WhatIf and the confirmation name each alias with its capcode or pattern,
    name and Id.

    Moving an alias onto a template with "Don't store pages" on (R96e)
    deletes the pages already stored for the capcodes it covers. Then it
    asks first, as ConfirmImpact High does, with the count; No leaves that
    alias as it was. -Force or -Confirm:$false goes ahead without asking,
    and -WhatIf says the count and changes nothing.

    .EXAMPLE
    Set-PagerArchiveAlias -Pattern 0100004 -Template 'Example Rescue'

    .EXAMPLE
    Get-PagerArchiveAlias -Name 'Test pager*' | Set-PagerArchiveAlias -Template 'Test service' -Force

    Moves the aliases onto a template whose pages aren't stored, deleting
    their stored pages without asking.

    .EXAMPLE
    Get-PagerArchiveAlias -Name 'Station*' | Set-PagerArchiveAlias -Template 'Example Fire' -WhatIf

    What if: Performing the operation "Change alias" on target "0100001 (Station 1, Id 1)".

    .EXAMPLE
    Set-PagerArchiveAlias -Id 12 -Ignored $false

    .EXAMPLE
    Set-PagerArchiveAlias -Name 'Network test*' -Ignored $true

    .INPUTS
    PagerArchive.Alias, or objects with an Id property, chosen by Id;
    objects with a Pattern property and no Id, by Pattern. System.String
    alias names by value.

    .OUTPUTS
    None, or PagerArchive.Alias with -PassThru.

    .LINK
    Get-PagerArchiveAlias

    .LINK
    Rename-PagerArchiveAlias
    #>
    [CmdletBinding(SupportsShouldProcess, ConfirmImpact = 'Medium', DefaultParameterSetName = 'Id')]
    [OutputType('PagerArchive.Alias')]
    param(
        # The Ids of the aliases to change, exactly. A piped object's Id
        # property binds here, and when it does, the Id chooses the alias and
        # its Pattern and Name are ignored. No wildcards.
        [Parameter(ValueFromPipelineByPropertyName, ParameterSetName = 'Pattern')]
        [Parameter(ValueFromPipelineByPropertyName, ParameterSetName = 'Name')]
        [Parameter(Mandatory, ValueFromPipelineByPropertyName, ParameterSetName = 'Id')]
        [long[]] $Id,

        # Capcodes or patterns of the aliases to change, exactly. No
        # wildcards.
        [Parameter(Mandatory, Position = 0, ValueFromPipelineByPropertyName, ParameterSetName = 'Pattern')]
        [Alias('Capcode')]
        [ValidateNotNullOrEmpty()]
        [string[]] $Pattern,

        # Names of the aliases to change. Accepts wildcards, matched
        # case-insensitively.
        [Parameter(Mandatory, ValueFromPipeline, ParameterSetName = 'Name')]
        [SupportsWildcards()]
        [ValidateNotNullOrEmpty()]
        [string[]] $Name,

        # The template's name; '' removes the template (text only). Default:
        # unchanged. No wildcards.
        [AllowEmptyString()]
        [ArgumentCompleter([PagerArchiveCompleter])]
        [string] $Template,

        # $true hides the aliases' pages from the default message list,
        # $false shows them. Default: unchanged.
        [Nullable[bool]] $Ignored,

        # Output each changed alias. Off by default.
        [switch] $PassThru,

        # Delete the stored pages a new template with "Don't store pages"
        # on covers without asking (R96e). Without it, that asks as
        # ConfirmImpact High does, with the count, unless -Confirm:$false is
        # given. Off by default.
        [switch] $Force
    )
    begin {
        $noAsk = $Force -and -not ($PSBoundParameters.ContainsKey('Confirm') -and $PSBoundParameters['Confirm'])
        if (-not $PSBoundParameters.ContainsKey('Template') -and $null -eq $Ignored) {
            $message = 'Nothing was changed: give -Template or -Ignored. To rename an alias, use Rename-PagerArchiveAlias.'
            $PSCmdlet.ThrowTerminatingError((New-PaErrorRecord -ErrorId 'nothing_to_change' -Category InvalidArgument -Message $message))
        }
        $templateId = $null
        try {
            if ($Template) {
                $templateId = (Find-PaTemplate -Name $Template).Id
            }
        } catch {
            $PSCmdlet.ThrowTerminatingError((Copy-PaErrorRecord -ErrorRecord $_ -TargetObject $Template))
        }
    }
    process {
        try {
            # An Id, when one is bound (a piped record), wins over its Pattern and Name.
            $aliases = if ($Id) { @(Find-PaAlias -Id $Id) } else { @(Find-PaAlias -Pattern $Pattern -Name $Name) }
        } catch {
            $PSCmdlet.WriteError((Copy-PaErrorRecord -ErrorRecord $_ -TargetObject $_.TargetObject))
            return
        }
        foreach ($alias in $aliases) {
            $target = Get-PaAliasTarget -Alias $alias
            $path = "/api/v1/admin/aliases/$($alias.Id)"
            if (-not $PSCmdlet.ShouldProcess($target, 'Change alias')) {
                # -WhatIf also says how many stored pages a new template
                # would delete.
                if ($WhatIfPreference -and $templateId) {
                    try {
                        $pages = Get-PaAliasDryRun -Method PUT -Path $path -Body (Get-PaAliasBody -Path $path -TemplateId $templateId -Ignored $Ignored -SetTemplate)
                        if ($pages -gt 0) { $null = Confirm-PaPageDeletion -Pages $pages -Target $target }
                    } catch {
                        $PSCmdlet.WriteError((Copy-PaErrorRecord -ErrorRecord $_ -TargetObject $alias))
                    }
                }
                continue
            }
            try {
                $body = Get-PaAliasBody -Path $path -TemplateId $templateId -Ignored $Ignored -SetTemplate:($PSBoundParameters.ContainsKey('Template'))
                $result = Invoke-PaAliasChange -Method PUT -Path $path -Body $body -Target $target -Force:$noAsk
                if (-not $result.Done) {
                    continue
                }
                if ($PassThru) {
                    Get-PaAliasList -Search $alias.Pattern | Where-Object -FilterScript { $_.Id -eq $alias.Id }
                }
            } catch {
                $PSCmdlet.WriteError((Copy-PaErrorRecord -ErrorRecord $_ -TargetObject $alias))
            }
        }
    }
}
